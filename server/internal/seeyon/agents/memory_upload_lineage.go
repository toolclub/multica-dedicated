package agents

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type uploadSourceSnapshot struct {
	archive  *uploadarchive.Archive
	treeKey  string
	manifest uploadarchive.Manifest
}

type uploadDeltaPlan struct {
	Incremental    bool
	CoverageRepair bool
	Detailed       bool
	DetailUpgrade  bool
	Supplement     bool
	Partial        bool
	PriorIDs        []string
	Changed         map[string]bool
	Pending         map[string][]protocol.MemoryArchiveRange
	CandidateRanges map[string][]protocol.MemoryArchiveRange
	Delta           *protocol.MemoryArchiveDelta
	SourceKey       string
}

func snapshotUpload(ctx context.Context, raw []byte) (uploadSourceSnapshot, error) {
	var s uploadSourceSnapshot
	a, err := uploadarchive.Open(raw)
	if err != nil {
		return s, problem(400, "memory_upload_invalid")
	}
	stamps, err := a.Manifest(ctx)
	if err != nil {
		return s, err
	}
	return uploadSourceSnapshot{a, a.PathKey(), stamps}, nil
}

// Only a clear revision/date suffix is allowed to erase a filename distinction.
// Two campaigns distributing the same template can still have different rules.
var archiveRevisionSuffix = regexp.MustCompile(`(?i)[-_. ()（）]+(v[0-9]+([._-][0-9]+)*|[0-9]{4}[-._][0-9]{1,2}[-._][0-9]{1,2}|[0-9]{8}|副本|copy|rev[0-9]+)[)）]?$`)

func archiveFamilyName(name string) string {
	s := strings.TrimSuffix(name, path.Ext(name))
	for {
		next := archiveRevisionSuffix.ReplaceAllString(s, "")
		if next == s || next == "" {
			return s
		}
		s = next
	}
}

// A date may identify the campaign itself. For a dated rename only reuse
// the family when the archive still carries one complete original filename
// as its common internal root. A generic directory is not independent proof.
func comparableUploadNames(old, next string, m uploadarchive.Manifest) bool {
	if archiveFamilyName(old) != archiveFamilyName(next) {
		return false
	}
	date := func(name string) bool { return archiveDateSuffix.MatchString(strings.TrimSuffix(name, path.Ext(name))) }
	if !date(old) && !date(next) {
		return true
	}
	left, right := strings.TrimSuffix(old, path.Ext(old)), strings.TrimSuffix(next, path.Ext(next))
	root := ""
	for p := range m {
		first, _, nested := strings.Cut(p, "/")
		if !nested || (first != left && first != right) || (root != "" && first != root) {
			return false
		}
		root = first
	}
	return root != ""
}

var archiveDateSuffix = regexp.MustCompile(`(?:[0-9]{4}[-._][0-9]{1,2}[-._][0-9]{1,2}|[0-9]{8})[)）]?$`)

func sourceForUpload(ctx context.Context, q *db.Queries, a Actor, in uploadInput, s uploadSourceSnapshot) (string, error) {
	key, err := q.SeeyonUploadNamedSource(ctx, db.SeeyonUploadNamedSourceParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, SourceKey: in.filename})
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	trees, err := q.SeeyonUploadSourceTrees(ctx, db.SeeyonUploadSourceTreesParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, TreeKey: s.treeKey})
	if err != nil {
		return "", err
	}
	var match string
	for _, tree := range trees {
		if !comparableUploadNames(tree.SourceKey, in.filename, s.manifest) {
			continue
		}
		var prev uploadarchive.Manifest
		if err = json.Unmarshal(tree.Manifest, &prev); err != nil {
			return "", err
		}
		if !s.manifest.SameTree(prev) {
			continue
		}
		if match != "" {
			return in.filename, nil
		}
		match = tree.SourceKey
	}
	if match != "" {
		return match, nil
	}
	return in.filename, nil
}

// Serialize revisions of one logical source, leaving other Agents and sources
// free to receive reports while this archive's citations are being verified.
func lockUploadSource(ctx context.Context, q *db.Queries, a Actor, agent, source string) error {
	return q.SeeyonMemoryScopeLock(ctx, "upload-source:"+a.WorkspaceID+":"+a.UserID+":"+agent+":"+source)
}

func lockUploadJobSource(ctx context.Context, q *db.Queries, ws, owner, runtime, daemon, id string) error {
	key, err := q.SeeyonUploadJobScope(ctx, db.SeeyonUploadJobScopeParams{WorkspaceID: ws, OwnerID: owner, ID: id, RuntimeID: runtime, DaemonID: daemon})
	if err != nil {
		return translateStoreError(err)
	}
	if !key.IsArchive {
		return nil
	}
	a := Actor{WorkspaceID: ws, UserID: owner, Human: true}
	if err = uploadGuard(ctx, q, a, key.AgentID); err != nil {
		return err
	}
	return lockUploadSource(ctx, q, a, key.AgentID, key.SourceKey)
}

func trackUpload(ctx context.Context, q *db.Queries, j db.SeeyonMemoryUpload) error {
	prev, err := q.SeeyonLegacyUploadHead(ctx, db.SeeyonLegacyUploadHeadParams{WorkspaceID: j.WorkspaceID, OwnerID: j.OwnerID, AgentID: j.AgentID, Filename: j.Filename})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		prev.ResultIds, err = q.SeeyonLegacyUploadMemoryIDs(ctx, db.SeeyonLegacyUploadMemoryIDsParams{WorkspaceID: j.WorkspaceID, OwnerID: j.OwnerID, AgentID: j.AgentID, Filename: j.Filename})
		if err != nil {
			return err
		}
	}
	if prev.ResultIds == nil {
		prev.ResultIds = []string{}
	}
	return q.SeeyonUploadTrackSource(ctx, db.SeeyonUploadTrackSourceParams{WorkspaceID: j.WorkspaceID, OwnerID: j.OwnerID, AgentID: j.AgentID, SourceKey: j.SourceKey, LatestJob: j.ID, LastFilename: j.Filename, HeadJob: prev.ID, ResultIds: prev.ResultIds})
}

// The preceding release could leave more than one pending revision of a
// filename. Initialize these lazily, including jobs accepted during a rolling
// server upgrade. A stale lease must be finalized before returning a conflict.
func prepareLegacyUpload(ctx context.Context, q *db.Queries, j db.SeeyonMemoryUpload) (bool, error) {
	if j.Archive == nil || j.SourceKey != "" {
		return true, nil
	}
	j.SourceKey = j.Filename
	latest, err := q.SeeyonLatestLegacyArchiveJob(ctx, db.SeeyonLatestLegacyArchiveJobParams{WorkspaceID: j.WorkspaceID, OwnerID: j.OwnerID, AgentID: j.AgentID, SourceKey: j.SourceKey})
	if err != nil {
		return false, err
	}
	if latest != j.ID {
		err = q.SeeyonUploadSupersede(ctx, db.SeeyonUploadSupersedeParams{WorkspaceID: j.WorkspaceID, OwnerID: j.OwnerID, AgentID: j.AgentID, SourceKey: j.SourceKey, ID: latest})
		return false, err
	}
	return true, trackUpload(ctx, q, j)
}

func uploadDelta(ctx context.Context, q *db.Queries, j db.SeeyonMemoryUpload, s uploadSourceSnapshot) (uploadDeltaPlan, error) {
	key := j.SourceKey
	if key == "" {
		key = j.Filename
	}
	plan := uploadDeltaPlan{SourceKey: key}
	head, err := q.SeeyonUploadSource(ctx, db.SeeyonUploadSourceParams{WorkspaceID: j.WorkspaceID, OwnerID: j.OwnerID, AgentID: j.AgentID, SourceKey: key})
	if errors.Is(err, pgx.ErrNoRows) {
		// A pending upload created by an older server can be claimed after the upgrade.
		j.SourceKey = key
		if err = trackUpload(ctx, q, j); err != nil {
			return plan, err
		}
		head, err = q.SeeyonUploadSource(ctx, db.SeeyonUploadSourceParams{WorkspaceID: j.WorkspaceID, OwnerID: j.OwnerID, AgentID: j.AgentID, SourceKey: key})
	}
	if err != nil {
		return plan, err
	}
	if head.LatestJob != j.ID {
		return plan, problem(409, "source_superseded")
	}
	plan.PriorIDs = head.ResultIds
	plan.Incremental = head.HeadJob != "" || len(head.ResultIds) > 0
	// A historical manifest records file identity, not which sources a model reviewed.
	// The next genuine selection must review the whole archive before diff-only work.
	if !plan.Incremental || len(head.Manifest) == 0 {
		return plan, nil
	}
	var prior uploadarchive.Manifest
	if err = json.Unmarshal(head.Manifest, &prior); err != nil {
		return plan, err
	}
	if !head.CoverageVerified || (j.DetailRequested && !head.DetailReviewed) {
		plan.CoverageRepair = maps.EqualFunc(s.manifest, prior, func(a, b uploadarchive.FileStamp) bool { return a.Equal(b) })
		plan.DetailUpgrade = plan.CoverageRepair && head.CoverageVerified && j.DetailRequested && !head.DetailReviewed
		return plan, nil
	}
	plan.Detailed = head.DetailReviewed
	plan.Changed = map[string]bool{}
	delta := protocol.MemoryArchiveDelta{Paths: []string{}, Ranges: map[string][]protocol.MemoryArchiveRange{}}
	for name, stamp := range s.manifest {
		old, found := prior[name]
		if found && old.Equal(stamp) {
			continue
		}
		plan.Changed[name] = true
		delta.Paths = append(delta.Paths, name)
		if ranges := stamp.ChangedRanges(old); len(ranges) > 0 {
			delta.Ranges[name] = ranges
		}
	}
	sort.Strings(delta.Paths)
	plan.Delta = &delta
	return plan, nil
}

func advanceUpload(ctx context.Context, q *db.Queries, j db.SeeyonMemoryUpload, s uploadSourceSnapshot, plan uploadDeltaPlan, ids []string, verified bool) error {
	raw, err := json.Marshal(s.manifest)
	if err != nil {
		return err
	}
	n, err := q.SeeyonUploadAdvanceSource(ctx, db.SeeyonUploadAdvanceSourceParams{WorkspaceID: j.WorkspaceID, OwnerID: j.OwnerID, AgentID: j.AgentID, SourceKey: plan.SourceKey, Job: j.ID, TreeKey: s.treeKey, Manifest: raw, Ids: ids, Verified: verified, Detailed: plan.Detailed})
	if err == nil && n != 1 {
		return problem(409, "source_superseded")
	}
	return err
}

// An old archive-capable client can return candidates from the whole ZIP.
// Apply exactly the same evidence scope on the server as for a delta-aware client.
func deltaCandidates(ctx context.Context, s uploadSourceSnapshot, p uploadDeltaPlan, in []protocol.MemoryExtractionCandidate) ([]protocol.MemoryExtractionCandidate, error) {
	if p.Delta == nil {
		return in, nil
	}
	byFile := map[string][]string{}
	needPositions := map[string]bool{}
	for _, c := range in {
		if _, exists := s.manifest[c.SourcePath]; !exists {
			return nil, uploadarchive.ErrEvidence
		}
		if c.SourceRange != nil && !s.archive.ValidRanges(c.SourcePath, []uploadarchive.ByteRange{*c.SourceRange}) {
			return nil, uploadarchive.ErrEvidence
		}
		if p.Changed[c.SourcePath] && (len(p.Delta.Ranges[c.SourcePath]) > 0 || c.SourceRange != nil) {
			byFile[c.SourcePath] = append(byFile[c.SourcePath], strings.TrimSpace(c.Evidence))
			if c.SourceRange != nil {
				needPositions[c.SourcePath] = true
			}
		}
	}
	verify, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	hits := map[string]map[string]string{}
	allByFile := map[string]map[string][]uploadarchive.Location{}
	for path, quotes := range byFile {
		if len(p.Delta.Ranges[path]) > 0 {
			m, err := s.archive.EvidenceContextsInRanges(verify, path, quotes, p.Delta.Ranges[path])
			if err != nil && !errors.Is(err, uploadarchive.ErrEvidence) {
				return nil, err
			}
			if errors.Is(err, uploadarchive.ErrEvidence) {
				var outside []string
				for _, q := range quotes {
					if _, ok := m[q]; !ok {
						outside = append(outside, q)
					}
				}
				// A real quotation from an unchanged paragraph is safely ignored.
				// A fabricated quotation must never advance the source head.
				if _, e := s.archive.EvidenceContexts(verify, path, outside); e != nil {
					return nil, e
				}
			}
			hits[path] = m
		}
		if needPositions[path] {
			locs, e := s.archive.LocateAll(verify, path, quotes, nil, nil)
			if e != nil {
				return nil, e
			}
			allByFile[path] = locs
		}
	}
	var out []protocol.MemoryExtractionCandidate
	for _, c := range in {
		if !p.Changed[c.SourcePath] {
			continue
		}
		quote := strings.TrimSpace(c.Evidence)
		if c.SourceRange != nil {
			loc, found := uploadarchive.MatchLocationInSpan(allByFile[c.SourcePath][quote], *c.SourceRange)
			if !found {
				return nil, uploadarchive.ErrEvidence
			}
			allowed := p.Delta.Ranges[c.SourcePath]
			if len(allowed) == 0 || archiveRangesOverlap(loc.Start, loc.End, allowed) {
				out = append(out, c)
			}
			continue
		}
		if len(p.Delta.Ranges[c.SourcePath]) == 0 || hits[c.SourcePath][quote] != "" {
			out = append(out, c)
		}
	}
	return out, nil
}

func archiveRangesOverlap(start, end int64, ranges []uploadarchive.ByteRange) bool {
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].End > start })
	return i < len(ranges) && ranges[i].Start < end
}

func saveUploadRevision(ctx context.Context, q *db.Queries, j db.SeeyonMemoryUpload, s uploadSourceSnapshot, plan uploadDeltaPlan, candidates []protocol.MemoryExtractionCandidate) ([]string, string, error) {
	selected, err := deltaCandidates(ctx, s, plan, candidates)
	if errors.Is(err, uploadarchive.ErrEvidence) || errors.Is(err, uploadarchive.ErrNotText) || errors.Is(err, uploadarchive.ErrInvalid) {
		return nil, "invalid_experience", nil
	}
	if err != nil {
		return nil, "", err
	}
	ids, counts, reason, err := saveUploadMemories(ctx, q, j, selected, plan)
	if err != nil || reason != "" {
		return nil, reason, err
	}
	data, err := json.Marshal(counts)
	if err != nil {
		return nil, "", err
	}
	if err = q.SeeyonUploadDeltaCounts(ctx, db.SeeyonUploadDeltaCountsParams{ID: j.ID, DeltaCounts: data}); err != nil {
		return nil, "", err
	}
	if j.Archive != nil && !plan.Partial {
		err = advanceUpload(ctx, q, j, s, plan, ids, true)
	}
	return ids, "", err
}

func backfillUploadSource(ctx context.Context, q *db.Queries, a Actor, in uploadInput, s uploadSourceSnapshot, key string, job db.SeeyonMemoryUploadInfo) error {
	if job.Status != "completed" || job.Filename != in.filename || job.Path != in.filename {
		return nil
	}
	params := db.SeeyonUploadSourceParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, SourceKey: key}
	head, err := q.SeeyonUploadSource(ctx, params)
	if err == nil && (head.LatestJob != job.ID || len(head.Manifest) != 0) {
		return nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// Only the current retained legacy head can be reconstructed by replaying
	// its exact original ZIP. An old client retry must not rewind this lineage.
	latest, err := q.SeeyonLatestLegacyArchiveJob(ctx, db.SeeyonLatestLegacyArchiveJobParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, SourceKey: key})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && latest != job.ID) {
		return nil
	}
	if err != nil {
		return err
	}
	j := db.SeeyonMemoryUpload{ID: job.ID, WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, SourceKey: key, Filename: in.filename, Archive: in.raw}
	if err = trackUpload(ctx, q, j); err != nil {
		return err
	}
	if err = backfillArchiveAnchors(ctx, q, j, in.raw, job.ResultIds); err != nil {
		return err
	}
	return advanceUpload(ctx, q, j, s, uploadDeltaPlan{SourceKey: key}, job.ResultIds, false)
}
