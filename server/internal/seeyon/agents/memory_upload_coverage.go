package agents

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type coverageCounts struct {
	Total       int                             `json:"total"`
	Reviewed    int                             `json:"reviewed"`
	Skipped     int                             `json:"skipped"`
	WithResults int                             `json:"with_results"`
	Resume      *protocol.MemoryArchiveCoverage `json:"resume,omitempty"`
	ResultPaths *[]string                       `json:"result_paths,omitempty"`
}

func storeCoverageCounts(ctx context.Context, q *db.Queries, job string, counts coverageCounts) error {
	raw, err := json.Marshal(counts)
	if err != nil {
		return err
	}
	return q.SeeyonUploadRecordCoverage(ctx, db.SeeyonUploadRecordCoverageParams{ID: job, CoverageCounts: raw})
}

// The daemon attests to semantic review. The server verifies that its receipt
// accounts for the exact authorized source set and that every exclusion is a
// genuinely unreadable source or an identical backup of a reviewed primary.
func validateArchiveCoverage(ctx context.Context, a *uploadarchive.Archive, delta *protocol.MemoryArchiveDelta, receipt *protocol.MemoryArchiveCoverage, candidates []protocol.MemoryExtractionCandidate) (coverageCounts, bool, error) {
	counts, _, ok, err := validateArchiveCoverageWithPrior(ctx, a, delta, receipt, candidates, nil)
	return counts, ok, err
}

func validateArchiveCoverageWithPrior(ctx context.Context, a *uploadarchive.Archive, delta *protocol.MemoryArchiveDelta, receipt *protocol.MemoryArchiveCoverage, candidates []protocol.MemoryExtractionCandidate, priorResultPaths []string) (coverageCounts, []string, bool, error) {
	var counts coverageCounts
	if receipt == nil {
		return counts, nil, false, nil
	}
	paths := a.Paths()
	if delta != nil {
		paths = delta.Paths
	}
	if len(receipt.Reviewed)+len(receipt.Skipped)+len(receipt.Pending) != len(paths) {
		return counts, nil, false, nil
	}
	const pending, reviewed, skipped, deferred = 0, 1, 2, 3
	states := make(map[string]int, len(paths))
	for _, p := range paths {
		states[p] = pending
	}
	for _, p := range receipt.Reviewed {
		if state, ok := states[p]; !ok || state != pending {
			return counts, nil, false, nil
		}
		states[p] = reviewed
	}
	for p, ranges := range receipt.Pending {
		if state, ok := states[p]; !ok || state != pending || len(ranges) == 0 || !a.ValidRanges(p, ranges) || receipt.Detailed {
			return counts, nil, false, nil
		}
		states[p] = deferred
	}
	verify, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for _, p := range receipt.Skipped {
		if state, ok := states[p]; !ok || state != pending {
			return counts, nil, false, nil
		}
		primary, err := a.PrimaryForBackup(verify, p)
		if err != nil {
			return counts, nil, false, err
		}
		if primary == p || (states[primary] != reviewed && states[primary] != deferred) {
			err = a.CheckReadable(verify, p)
			if verify.Err() != nil {
				return counts, nil, false, verify.Err()
			}
			if err == nil {
				return counts, nil, false, nil
			}
		}
		states[p] = skipped
	}
	resultPaths := map[string]bool{}
	for _, p := range priorResultPaths {
		if states[p] == reviewed || states[p] == deferred {
			resultPaths[p] = true
		}
	}
	for _, c := range candidates {
		if states[c.SourcePath] != reviewed && states[c.SourcePath] != deferred {
			return counts, nil, false, nil
		}
		resultPaths[c.SourcePath] = true
	}
	orderedPaths := make([]string, 0, len(resultPaths))
	for p := range resultPaths {
		orderedPaths = append(orderedPaths, p)
	}
	slices.Sort(orderedPaths)
	return coverageCounts{Total: len(paths), Reviewed: len(receipt.Reviewed), Skipped: len(receipt.Skipped), WithResults: len(resultPaths)}, orderedPaths, true, nil
}

func archiveResume(j db.SeeyonMemoryUpload) *protocol.MemoryArchiveCoverage {
	resume, _ := archiveResumeState(j)
	return resume
}

func archiveResumeState(j db.SeeyonMemoryUpload) (*protocol.MemoryArchiveCoverage, []string) {
	var saved coverageCounts
	_ = json.Unmarshal(j.CoverageCounts, &saved)
	var paths []string
	if saved.ResultPaths != nil {
		paths = *saved.ResultPaths
	}
	return saved.Resume, paths
}

func remainingArchiveWork(progress *protocol.MemoryArchiveCoverage) *protocol.MemoryArchiveDelta {
	if progress == nil {
		return nil
	}
	delta := &protocol.MemoryArchiveDelta{Ranges: progress.Pending}
	for path := range progress.Pending {
		delta.Paths = append(delta.Paths, path)
	}
	slices.Sort(delta.Paths)
	return delta
}

func joinArchiveReview(before, current *protocol.MemoryArchiveCoverage) *protocol.MemoryArchiveCoverage {
	if before == nil || current == nil {
		return current
	}
	return &protocol.MemoryArchiveCoverage{
		Reviewed: append(slices.Clone(before.Reviewed), current.Reviewed...),
		Skipped:  append(slices.Clone(before.Skipped), current.Skipped...),
		Pending:  current.Pending, Detailed: current.Detailed,
	}
}

func canResumeArchive(delta *protocol.MemoryArchiveDelta, receipt *protocol.MemoryArchiveCoverage) bool {
	if delta == nil || receipt == nil {
		return true
	}
	for path, spans := range receipt.Pending {
		if !slices.Contains(delta.Paths, path) {
			return false
		}
		allowed := delta.Ranges[path]
		if allowed == nil {
			continue
		}
		for _, span := range spans {
			end := span.Start
			for _, scope := range allowed {
				if scope.Start > end {
					break
				}
				end = max(end, scope.End)
				if end >= span.End {
					break
				}
			}
			if end < span.End {
				return false
			}
		}
	}
	return true
}

func reviewedArchiveRanges(work *protocol.MemoryArchiveDelta, pending map[string][]protocol.MemoryArchiveRange) map[string][]protocol.MemoryArchiveRange {
	if work == nil && len(pending) == 0 {
		return nil
	}
	out := map[string][]protocol.MemoryArchiveRange{}
	if work != nil {
		for path, ranges := range work.Ranges {
			if len(ranges) > 0 {
				out[path] = slices.Clone(ranges)
			}
		}
	}
	for path, excluded := range pending {
		if len(excluded) == 0 {
			continue
		}
		base := out[path]
		if len(base) == 0 {
			base = []protocol.MemoryArchiveRange{{Start: 0, End: math.MaxInt64}}
		}
		out[path] = subtractArchiveRanges(base, excluded)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func subtractArchiveRanges(base, excluded []protocol.MemoryArchiveRange) []protocol.MemoryArchiveRange {
	sorted := slices.Clone(excluded)
	slices.SortFunc(sorted, func(a, b protocol.MemoryArchiveRange) int {
		if a.Start != b.Start {
			if a.Start < b.Start {
				return -1
			}
			return 1
		}
		if a.End < b.End {
			return -1
		}
		if a.End > b.End {
			return 1
		}
		return 0
	})
	var out []protocol.MemoryArchiveRange
	for _, r := range base {
		cur := r.Start
		for _, ex := range sorted {
			if ex.End <= cur {
				continue
			}
			if ex.Start >= r.End {
				break
			}
			if ex.Start > cur {
				out = append(out, protocol.MemoryArchiveRange{Start: cur, End: ex.Start})
			}
			if ex.End > cur {
				cur = ex.End
			}
			if cur >= r.End {
				break
			}
		}
		if cur < r.End {
			out = append(out, protocol.MemoryArchiveRange{Start: cur, End: r.End})
		}
	}
	return out
}
