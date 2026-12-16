package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (s *Store) UploadExtractionPending(ctx context.Context, ws, owner, runtime, daemon string, allowArchive bool) ([]string, error) {
	return db.New(s.Pool).SeeyonUploadPending(ctx, db.SeeyonUploadPendingParams{WorkspaceID: ws, OwnerID: owner, RuntimeID: runtime, Daemon: daemon, AllowArchive: allowArchive})
}
func lockUpload(ctx context.Context, q *db.Queries, ws, owner, runtime, daemon, id string, allowArchive bool) (db.SeeyonUploadLockRow, error) {
	row, err := q.SeeyonUploadLock(ctx, db.SeeyonUploadLockParams{WorkspaceID: ws, OwnerID: owner, RuntimeID: runtime, DaemonID: pgtype.Text{String: daemon, Valid: daemon != ""}, ID: id, AllowArchive: allowArchive})
	return row, translateStoreError(err)
}
func (s *Store) ClaimUploadExtraction(ctx context.Context, ws, owner, runtime, daemon, id string, allowArchive bool) (*protocol.MemoryExtractionCommand, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if _, err = q.SeeyonPlazaStoreLockWorkspaceForPublish(ctx, ws); err != nil {
		return nil, translateStoreError(err)
	}
	if err = lockUploadJobSource(ctx, q, ws, owner, runtime, daemon, id); err != nil {
		return nil, err
	}
	locked, err := lockUpload(ctx, q, ws, owner, runtime, daemon, id, allowArchive)
	if err != nil {
		return nil, err
	}
	j := locked.SeeyonMemoryUpload
	if (j.Status != "queued" && j.Status != "running") || time.Now().Before(j.AvailableAt.Time) {
		return nil, problem(409, "memory_extraction_not_ready")
	}
	active, err := prepareLegacyUpload(ctx, q, j)
	if err != nil {
		return nil, err
	}
	if !active {
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		return nil, problem(409, "source_superseded")
	}
	if j.Attempts >= maxExtractionAttempts {
		if err = q.SeeyonUploadFinish(ctx, db.SeeyonUploadFinishParams{ID: id, Status: "failed", ErrorCode: "lease_expired", Ids: append([]string{}, j.ResultIds...)}); err != nil {
			return nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		return nil, problem(409, "memory_extraction_finished")
	}
	token := NewID()
	lease := 4 * time.Minute
	cmd := &protocol.MemoryExtractionCommand{QuotaBackoff: true, ID: id, ClaimToken: token, AgentID: j.AgentID, Model: locked.TargetModel, Route: locked.TargetRoute, Source: j.Content, Archive: j.Archive}
	if allowArchive && (j.Archive != nil || isMemoryDocument(j.Filename)) {
		supported, e := q.SeeyonUploadSupportsDetailReview(ctx, db.SeeyonUploadSupportsDetailReviewParams{WorkspaceID: ws, OwnerID: owner, AgentID: j.AgentID})
		if e != nil {
			return nil, e
		}
		cmd.DetailedReview = supported
		j.DetailRequested = j.DetailRequested || supported
	}
	if j.Archive != nil {
		snap, e := snapshotUpload(ctx, j.Archive)
		if e != nil {
			return nil, e
		}
		plan, e := uploadDelta(ctx, q, j, snap)
		if e != nil {
			return nil, e
		}
		cmd.ArchiveDelta = plan.Delta
		cmd.SourceSpans = cmd.DetailedReview
		if resumed := remainingArchiveWork(archiveResume(j)); resumed != nil {
			cmd.ArchiveDelta = resumed
		}
		var paths []string
		var ranges map[string][]uploadarchive.ByteRange
		if cmd.ArchiveDelta != nil {
			paths, ranges = cmd.ArchiveDelta.Paths, cmd.ArchiveDelta.Ranges
		}
		budget := snap.archive.ReviewBudget(paths, ranges)
		if cmd.DetailedReview {
			// Dense sources can require both focused reviews and many evidence batches.
			budget = min(protocol.MaxDetailedReviewSeconds*time.Second, 3*budget)
		}
		cmd.ArchiveReviewSeconds = int(budget / time.Second)
		cmd.ArchiveResultLimit = agentmemory.MaxPrivateLibraryEntries
		lease = budget + 2*time.Minute
	}
	if j.Archive == nil && cmd.DetailedReview {
		cmd.DocumentName = j.Filename
		cmd.ArchiveReviewSeconds = 18 * 60
		cmd.ArchiveResultLimit = agentmemory.MaxPrivateLibraryEntries
		lease = 20 * time.Minute
	}
	until, err := q.SeeyonUploadLease(ctx, db.SeeyonUploadLeaseParams{ID: id, ClaimToken: token, DetailRequested: j.DetailRequested, RuntimeID: runtime, DaemonID: daemon, Route: locked.TargetRoute, Model: locked.TargetModel, LeaseSeconds: int32(lease / time.Second)})
	if err != nil {
		return nil, err
	}
	cmd.ExpiresAt = until.Time.UnixMilli()
	return cmd, tx.Commit(ctx)
}

func (s *Store) ReportUploadExtraction(ctx context.Context, ws, owner, runtime, daemon, id string, r protocol.MemoryExtractionReport, allowArchive bool) error {
	if r.ClaimToken == "" || r.RetryAfterSeconds < 0 || len(r.Candidates) > agentmemory.MaxPrivateLibraryEntries || (r.ErrorCode != "" && (len(r.Candidates) > 0 || r.ArchiveCoverage != nil || r.DocumentReviewed)) {
		return problem(400, "invalid_extraction_report")
	}
	if r.QuotaDeferred && (r.ErrorCode != "" || r.ArchiveCoverage == nil || len(r.ArchiveCoverage.Pending) == 0) {
		return problem(400, "invalid_extraction_report")
	}
	switch r.ErrorCode {
	case "", "quota_deferred", "preempted", "model_failed", "route_changed", "memory_limit_exceeded", "memory_library_limit_exceeded", "memory_storage_budget_exceeded":
	default:
		return problem(400, "invalid_extraction_report")
	}
	raw, _ := json.Marshal(r)
	digest := Digest(raw)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if _, err = q.SeeyonPlazaStoreLockWorkspaceForPublish(ctx, ws); err != nil {
		return translateStoreError(err)
	}
	if err = lockUploadJobSource(ctx, q, ws, owner, runtime, daemon, id); err != nil {
		return err
	}
	locked, err := lockUpload(ctx, q, ws, owner, runtime, daemon, id, allowArchive)
	if err != nil {
		return err
	}
	job := locked.SeeyonMemoryUpload
	if (r.ErrorCode == "memory_limit_exceeded" || r.ErrorCode == "memory_library_limit_exceeded" || r.ErrorCode == "memory_storage_budget_exceeded") && (!allowArchive || (job.Archive == nil && !job.DetailRequested)) {
		return problem(400, "invalid_extraction_report")
	}
	if job.ClaimToken != r.ClaimToken {
		return problem(409, "memory_extraction_claim_changed")
	}
	if job.Status != "running" {
		if job.ReportDigest == digest {
			return nil
		}
		return problem(409, "memory_extraction_claim_changed")
	}
	if !time.Now().Before(job.AvailableAt.Time) {
		return problem(409, "memory_extraction_lease_expired")
	}
	active, err := prepareLegacyUpload(ctx, q, job)
	if err != nil {
		return err
	}
	if !active {
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		return problem(409, "source_superseded")
	}
	finish := db.SeeyonUploadFinishParams{ID: id, Status: "failed", ReportDigest: digest, Ids: append([]string{}, job.ResultIds...)}
	switch r.ErrorCode {
	case "memory_limit_exceeded", "memory_library_limit_exceeded", "memory_storage_budget_exceeded":
		finish.ErrorCode = r.ErrorCode
	case "route_changed":
		finish.ErrorCode = "runtime_changed"
	case "quota_deferred":
		finish.Status = "queued"
		finish.Preemption = 1
		finish.RetryAfterSeconds = quotaRetrySeconds(r.RetryAfterSeconds)
	case "preempted":
		finish.Status = "queued"
		finish.Preemption = 1
	case "model_failed":
		if job.Attempts < maxExtractionAttempts {
			finish.Status = "queued"
		} else {
			finish.ErrorCode = "model_failed"
		}
	default:
		var snap uploadSourceSnapshot
		var plan uploadDeltaPlan
		var coverage coverageCounts
		if r.DocumentReviewed {
			if job.Archive != nil || !job.DetailRequested || !allowArchive || r.ArchiveCoverage != nil {
				return problem(400, "invalid_extraction_report")
			}
			plan.Detailed = true
		}
		if job.Archive != nil {
			snap, err = snapshotUpload(ctx, job.Archive)
			if err != nil {
				return err
			}
			plan, err = uploadDelta(ctx, q, job, snap)
			if err != nil {
				return err
			}
			resume, priorResultPaths := archiveResumeState(job)
			if r.SourceSpans && !job.DetailRequested || r.ArchiveCoverage != nil && len(r.ArchiveCoverage.Pending) > 0 && !r.SourceSpans {
				return problem(400, "invalid_extraction_report")
			}
			remaining := remainingArchiveWork(resume)
			work := plan.Delta
			if remaining != nil {
				work = remaining
			}
			if !canResumeArchive(work, r.ArchiveCoverage) {
				return problem(400, "invalid_extraction_report")
			}
			if remaining != nil {
				changed := make(map[string]bool, len(remaining.Paths))
				for _, path := range remaining.Paths {
					changed[path] = true
				}
				r.Candidates, err = deltaCandidates(ctx, snap, uploadDeltaPlan{Delta: remaining, Changed: changed}, r.Candidates)
				if err != nil {
					return problem(400, "invalid_extraction_report")
				}
				for _, id := range job.ResultIds {
					if !slices.Contains(plan.PriorIDs, id) {
						plan.PriorIDs = append(plan.PriorIDs, id)
					}
				}
				plan.Incremental = len(plan.PriorIDs) > 0 || plan.Incremental
			}
			r.ArchiveCoverage = joinArchiveReview(resume, r.ArchiveCoverage)
			counts, resultPaths, ok, e := validateArchiveCoverageWithPrior(ctx, snap.archive, plan.Delta, r.ArchiveCoverage, r.Candidates, priorResultPaths)
			if e != nil {
				return e
			}
			if !ok {
				finish.ErrorCode = "incomplete_coverage"
				break
			}
			plan.CandidateRanges = reviewedArchiveRanges(work, r.ArchiveCoverage.Pending)
			coverage = counts
			// A diff is detailed only when the unchanged base and its replacement were reviewed.
			plan.Detailed = (r.ArchiveCoverage.Detailed || r.SourceSpans) && (plan.Delta == nil || plan.Detailed)
			plan.Supplement = (r.SourceSpans || resume != nil) && plan.CoverageRepair
			plan.Partial = len(r.ArchiveCoverage.Pending) > 0
			if plan.Partial {
				plan.Pending = r.ArchiveCoverage.Pending
				coverage.Resume = r.ArchiveCoverage
				if len(resultPaths) > 0 {
					coverage.ResultPaths = &resultPaths
				}
				// The first partial pass may have verified no reusable cards.
				// Persist its source progress so it is never treated as a new upload.
				plan.Incremental = true
			}

		}
		ids, reason, e := saveUploadRevision(ctx, q, job, snap, plan, r.Candidates)
		if e != nil {
			return e
		}
		if reason == "" {
			finish.Ids = ids
			finish.Status = "completed"
			if plan.Partial {
				finish.Status, finish.ErrorCode = "failed", "partial_review"
				if r.QuotaDeferred {
					finish.Preemption = 1
					finish.RetryAfterSeconds = quotaRetrySeconds(r.RetryAfterSeconds)
				}
				if r.QuotaDeferred || job.Attempts < maxExtractionAttempts {
					finish.Status, finish.ErrorCode = "queued", ""
				}
			}
			if job.Archive != nil {
				if err = storeCoverageCounts(ctx, q, job.ID, coverage); err != nil {
					return err
				}
			}
		} else {
			finish.ErrorCode = reason
		}
	}
	if finish.Status == "queued" && r.RetryAfterSeconds > 0 {
		finish.RetryAfterSeconds = int32(min(r.RetryAfterSeconds, 3600))
	}
	if err = q.SeeyonUploadFinish(ctx, finish); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Changes are planned under the same scope lock as manual edits and quota
// checks. No write is made until each new citation and each proposed match has
// been verified, so a rejection leaves the previous revision intact.
func saveUploadMemories(ctx context.Context, q *db.Queries, j db.SeeyonMemoryUpload, candidates []protocol.MemoryExtractionCandidate, plan uploadDeltaPlan) ([]string, uploadDeltaCounts, string, error) {
	var counts uploadDeltaCounts
	if len(candidates) == 0 && !plan.Incremental {
		return nil, counts, "no_experience", nil
	}
	a := Actor{UserID: j.OwnerID, WorkspaceID: j.WorkspaceID, Human: true}
	scope, err := resolveMemoryScope(ctx, q, a, "", j.AgentID)
	if err != nil {
		return nil, counts, "", err
	}
	if err = q.SeeyonMemoryScopeLock(ctx, a.WorkspaceID+":agent:"+j.AgentID); err != nil {
		return nil, counts, "", err
	}
	rows, err := listMemoryScope(ctx, q, a, scope)
	if err != nil {
		return nil, counts, "", err
	}
	if plan.SourceKey == "" {
		plan.SourceKey = j.Filename
	}
	var origins []uploadOrigin
	locations := map[string]map[string]uploadarchive.Location{}
	allScopedLocations := map[string]map[string][]uploadarchive.Location{}
	if j.Archive != nil {
		archive, e := uploadarchive.Open(j.Archive)
		if e != nil {
			return nil, counts, "invalid_experience", nil
		}
		quotes := map[string][]string{}
		for _, c := range candidates {
			quote := strings.TrimSpace(c.Evidence)
			if c.SourcePath == "" || len(quote) < 8 || len(quote) > 1600 {
				return nil, counts, "invalid_experience", nil
			}
			if c.SourceRange != nil && !archive.ValidRanges(c.SourcePath, []uploadarchive.ByteRange{*c.SourceRange}) {
				return nil, counts, "invalid_experience", nil
			}
			quotes[c.SourcePath] = append(quotes[c.SourcePath], quote)
		}
		verify, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if e = archive.VerifyAll(verify, quotes); e != nil {
			if ctx.Err() != nil {
				return nil, counts, "", ctx.Err()
			}
			return nil, counts, "invalid_experience", nil
		}
		origins, e = uploadOrigins(ctx, q, j, plan)
		if e != nil {
			return nil, counts, "", e
		}
		for i := range origins {
			o := &origins[i]
			if (plan.Changed == nil || plan.Changed[o.m.SourcePath]) && o.m.SourceEvidence != "" {
				quotes[o.m.SourcePath] = append(quotes[o.m.SourcePath], o.m.SourceEvidence)
			}
		}
		collapseLocations := func(all map[string][]uploadarchive.Location) map[string]uploadarchive.Location {
			collapsed := make(map[string]uploadarchive.Location, len(all))
			for q, list := range all {
				if len(list) == 1 {
					collapsed[q] = list[0]
				} else if len(list) > 1 {
					first := list[0]
					first.Ambiguous = true
					first.SingleUnit = false
					collapsed[q] = first
				}
			}
			return collapsed
		}
		for path, words := range quotes {
			var previous []*uploadOrigin
			for i := range origins {
				if origins[i].m.SourcePath == path {
					previous = append(previous, &origins[i])
				}
			}
			allWhole, e := archive.LocateAll(verify, path, words, nil, func(l uploadarchive.Location) {
				if len(previous) == 0 {
					return
				}
				h := newUploadAnchor(plan.SourceKey, "", l)
				for _, o := range previous {
					if o.anchor.Quote == "" {
						oldValues := markedValues(strings.TrimSpace(o.m.SourceEvidence))
						if oldValues != "" && strings.Contains(markedValues(l.Unit), oldValues) && !strings.Contains(l.Unit, o.m.SourceEvidence) {
							o.revised = true
						}
						continue
					}
					if o.anchor.Section == h.Section && o.anchor.Unit != "" && o.anchor.Unit == h.Unit {
						o.unitPresent = true
						if (plan.DetailUpgrade || plan.Supplement) && o.deleted {
							if o.protectedUnit.End == 0 {
								o.protectedUnit.Start = l.Start
							}
							o.protectedUnit.End = l.End
						}
					}
					if o.anchor.Section != h.Section || o.anchor.Unit == h.Unit {
						continue
					}
					if (o.anchor.ValueUnit != "" && o.anchor.ValueUnit == h.ValueUnit) || (!o.anchor.InlineScope && !h.InlineScope && ((o.anchor.Key != "" && o.anchor.Key == h.Key) || (o.anchor.SingleUnit && o.anchor.Section != "" && h.Unit != ""))) {
						o.revised = true
					}
				}
			})
			if errors.Is(e, uploadarchive.ErrMissing) {
				continue
			}
			if e != nil {
				return nil, counts, "", e
			}
			loc := collapseLocations(allWhole)
			allScoped := allWhole
			locateRanges := plan.CandidateRanges[path]
			if len(locateRanges) == 0 && plan.Delta != nil {
				locateRanges = plan.Delta.Ranges[path]
			}
			if len(locateRanges) > 0 {
				// The same quotation may exist in two sections in one file.
				// Attribute the new claim to the resumed or changed occurrence,
				// while old origins still resolve against the entire document.
				scopedAll, e := archive.LocateAll(verify, path, words, locateRanges, nil)
				if e != nil {
					return nil, counts, "", e
				}
				allScoped = scopedAll
				locations[path] = collapseLocations(scopedAll)
			} else {
				locations[path] = loc
			}
			allScopedLocations[path] = allScoped
			for _, o := range previous {
				if o.anchor.Section != "" {
					o.current, o.sourcePresent = uploadarchive.MatchLocationInSection(allWhole[o.m.SourceEvidence], o.anchor.Section)
				} else {
					o.current, o.sourcePresent = loc[o.m.SourceEvidence]
				}
				if o.sourcePresent && !o.current.Ambiguous && o.anchor.Section == o.current.Heading && o.anchor.Unit != "" && Digest([]byte(o.current.Unit)) == o.anchor.Unit {
					o.unitPresent = true
				}
			}
		}
		for _, c := range candidates {
			if c.SourceRange == nil {
				continue
			}
			quote := strings.TrimSpace(c.Evidence)
			l, found := uploadarchive.MatchLocationInSpan(allScopedLocations[c.SourcePath][quote], *c.SourceRange)
			if !found {
				return nil, counts, "invalid_experience", nil
			}
			if locations[c.SourcePath] == nil {
				locations[c.SourcePath] = map[string]uploadarchive.Location{}
			}
			locations[c.SourcePath][detailQuoteKey(c)] = l
		}
	} else if !plan.Detailed && len(candidates) > 12 {
		return nil, counts, "invalid_experience", nil
	}

	var writes []uploadChange
	dispositions := map[string]string{}
	ids := []string{}
	set := func(id, status string, visible bool) {
		if _, ok := dispositions[id]; !ok && visible {
			ids = append(ids, id)
		}
		dispositions[id] = status
	}
	for _, o := range origins {
		if o.deleted || o.m.ManuallyEdited {
			set(o.m.ID, "protected", !o.deleted)
		} else {
			set(o.m.ID, "unchanged", true)
		}
	}
	// During a same-bytes coverage repair, the old run may have missed a second
	// issue in the same paragraph. Reserve exact old results before considering
	// weaker citation-only matches so report ordering cannot swallow that issue.
	reserved := map[string]bool{}
	detailUpgrade := plan.DetailUpgrade && plan.Detailed && !plan.Supplement
	splitParents := make(map[string]bool)
	var splitRevisions []splitQuoteRevision
	var additions map[detailCitation]bool
	matchOrigins := origins
	if plan.Supplement {
		matchOrigins = nil
	} else if detailUpgrade {
		additions = detailReviewAdditions(origins, locations, candidates, splitParents)
		matchOrigins = nil
	} else if plan.CoverageRepair {
		for _, c := range candidates {
			cl := locations[c.SourcePath][detailQuoteKey(c)]
			for _, o := range origins {
				if !o.deleted && !o.m.ManuallyEdited && o.sourcePresent && !o.current.Ambiguous &&
					o.m.SourcePath == c.SourcePath && o.m.SourceEvidence == strings.TrimSpace(c.Evidence) &&
					(c.SourceRange == nil || cl.Ambiguous || o.anchor.Section == "" || o.anchor.Section == cl.Heading) &&
					o.m.Title == c.Title && o.m.Summary == c.Summary && o.m.Content == c.Content {
					reserved[o.m.ID] = true
				}
			}
		}
	}
	seen := map[string]bool{}
	handled := map[string]bool{}
	for _, c := range candidates {
		quote := strings.TrimSpace(c.Evidence)
		if !c.Reviewed || len(quote) < 8 || len(quote) > 1600 || len(c.Content) > 8192 || (j.Archive == nil && (c.SourcePath != "" || c.SourceRange != nil || !strings.Contains(j.Content, quote))) || cleanExtractionText(quote) == "" || cleanExtractionText(c.Content) == "" || cleanExtractionText(c.Title) == "" || cleanExtractionText(c.Summary) == "" {
			return nil, counts, "invalid_experience", nil
		}
		m, e := validateMemory(memoryInput{Kind: "experience", Title: c.Title, Summary: c.Summary, Category: extractedCategory(c.Title), Content: c.Content, Status: "active", LoadMode: "on_demand"}, scope)
		if e != nil {
			return nil, counts, "invalid_experience", nil
		}
		m.SourceType = "upload"
		m.SourceFile = j.Filename
		m.SourcePath = j.Path
		m.SourceEvidence = quote
		m.UpdatedBy = a.UserID
		if j.Archive != nil {
			m.SourcePath = c.SourcePath
		}
		l := locations[m.SourcePath][detailQuoteKey(c)]
		scopeIdentity := m.SourcePath
		if j.Archive != nil && c.SourceRange != nil {
			scopeIdentity = fmt.Sprintf("%s\x00%d:%d", m.SourcePath, l.Start, l.End)
		}
		identity := strings.Join([]string{scopeIdentity, quote, m.Title, m.Summary, m.Content}, "\x00")
		if seen[identity] {
			continue
		}
		seen[identity] = true
		h := newUploadAnchor(plan.SourceKey, quote, l)
		if plan.Supplement && alreadySavedUploadCard(origins, m, h, l) {
			continue
		}
		if detailUpgrade {
			key := detailCitation{m.SourcePath, detailQuoteKey(c)}
			if !additions[key] {
				continue
			}
			delete(additions, key)
		}
		if l.Ambiguous && plan.Incremental {
			return nil, counts, "unresolved_update", nil
		}
		best, index, ties := 0, -1, 0
		var modified bool
		var unknownDeletion bool
		for i, o := range matchOrigins {
			if o.deleted && o.m.SourcePath == m.SourcePath && o.anchor.Quote == "" {
				unknownDeletion = true
			}
			if reserved[o.m.ID] && o.m.SourcePath == m.SourcePath && o.m.SourceEvidence == m.SourceEvidence &&
				o.m.Content != m.Content && o.m.Title != m.Title {
				continue
			}
			score, edit := originMatch(o, m, h, l)
			if score > best {
				best, index, ties, modified = score, i, 1, edit
			} else if score != 0 && score == best {
				ties++
			}
		}
		if ties > 1 {
			if modified || plan.CoverageRepair {
				return nil, counts, "unresolved_update", nil
			}
			continue // Multiple already-stored findings share this unchanged citation.
		}
		action, prev := "created", ""
		if index >= 0 {
			o := origins[index]
			if handled[o.m.ID] && (modified || plan.CoverageRepair) {
				return nil, counts, "unresolved_update", nil
			}
			handled[o.m.ID] = true
			m.ID = o.m.ID
			if o.deleted || o.m.ManuallyEdited {
				if o.anchor != h && j.Archive != nil {
					writes = append(writes, uploadChange{o.m, o.m.Checksum, h, "anchor"})
				}
				continue
			}
			if !modified {
				if o.anchor.Quote == "" && j.Archive != nil {
					writes = append(writes, uploadChange{o.m, o.m.Checksum, h, "anchor"})
				}
				continue
			}
			if before := valueFingerprint(o.m.SourceEvidence); before != "" && before == valueFingerprint(m.SourceEvidence) && !o.anchor.Ambiguous && !l.Ambiguous {
				splitRevisions = append(splitRevisions, splitQuoteRevision{o.m.SourcePath, o.anchor.Section, o.anchor.Unit, o.m.SourceEvidence, m.SourceEvidence, l.Unit})
			}
			h.SplitParent = o.anchor.SplitParent
			m.Status = o.m.Status
			if m.Status == "disabled" {
				m.RestoreStatus = o.m.RestoreStatus
			}
			action, prev = "updated", o.m.Checksum
		} else {
			// Older !77 tombstones deliberately no longer contain the original
			// quote. When we cannot identify the deleted finding in this file,
			// a new model paraphrase must not resurrect deleted private data.
			if unknownDeletion {
				return nil, counts, "unresolved_update", nil
			}
			m.ID = extractionID(a.WorkspaceID, a.UserID, j.AgentID, j.ID, identity)
			m.Status = "pending"
			if len(rows) >= agentmemory.MaxPrivateLibraryEntries {
				return nil, counts, "memory_library_limit_exceeded", nil
			}
		}
		m.Checksum = memoryChecksum(m)
		if action == "updated" {
			for i := range rows {
				if rows[i].ID == m.ID {
					rows[i] = m
					break
				}
			}
			set(m.ID, "updated", true)
		} else {
			rows = append(rows, m)
			set(m.ID, "inserted", true)
		}
		writes = append(writes, uploadChange{m, prev, h, action})
	}
	type sourceUnit struct{ path, section, hash string }
	verifiedUnits := make(map[sourceUnit]string)
	staleOverviews := make(map[string]bool)
	for _, o := range origins {
		if unit := revisedSplitSource(o, splitRevisions); unit != "" {
			verifiedUnits[sourceUnit{o.m.SourcePath, o.anchor.Section, o.anchor.Unit}] = unit
			staleOverviews[o.m.ID] = true
		}
	}
	for _, o := range origins {
		if splitParents[o.m.ID] && !o.anchor.SplitParent {
			h := o.anchor
			h.SplitParent = true
			writes = append(writes, uploadChange{o.m, o.m.Checksum, h, "anchor"})
		}
		if plan.Supplement || detailUpgrade || !o.revised || o.unitPresent || handled[o.m.ID] || o.m.ManuallyEdited || o.deleted || len(plan.Pending[o.m.SourcePath]) > 0 {
			continue
		}
		if o.sourcePresent && !o.current.Ambiguous && o.current.Unit != "" && verifiedUnits[sourceUnit{o.m.SourcePath, o.anchor.Section, o.anchor.Unit}] == o.current.Unit {
			continue // a sibling quotation survived byte-for-byte in the verified replacement line
		}
		if !staleOverviews[o.m.ID] {
			return nil, counts, "unresolved_update", nil
		}
		if o.m.Status == "active" || o.m.Status == "searchable" {
			m := o.m
			m.Status = "pending"
			m.Checksum = memoryChecksum(m)
			for i := range rows {
				if rows[i].ID == m.ID {
					rows[i] = m
					break
				}
			}
			writes = append(writes, uploadChange{m, o.m.Checksum, o.anchor, "updated"})
			set(m.ID, "updated", true)
			counts.ReviewRequired++
		}
	}
	activateNewUploads(rows, writes, plan.Detailed, &counts)
	if e := checkPrivateLibraryBudget(rows); e != nil {
		var budget *APIError
		if errors.As(e, &budget) {
			return nil, counts, budget.Code, nil
		}
		return nil, counts, "", e
	}
	for _, w := range writes {
		m := w.m
		if w.action != "anchor" {
			raw, e := json.Marshal(m)
			if e != nil {
				return nil, counts, "", e
			}
			var n int64
			if w.action == "updated" {
				n, e = q.SeeyonMemoryUpdate(ctx, db.SeeyonMemoryUpdateParams{ID: m.ID, WorkspaceID: a.WorkspaceID, PreviousChecksum: w.previous, Data: raw, Checksum: m.Checksum})
			} else {
				n, e = q.SeeyonMemoryInsert(ctx, db.SeeyonMemoryInsertParams{ID: m.ID, WorkspaceID: a.WorkspaceID, Scope: "agent", ScopeID: j.AgentID, Data: raw, Checksum: m.Checksum})
			}
			if e != nil {
				return nil, counts, "", e
			}
			if n != 1 {
				return nil, counts, "", problem(409, "memory_upload_result_conflict")
			}
			if e = recordMemoryEvent(ctx, q, a, scope, m, w.previous, w.action); e != nil {
				return nil, counts, "", e
			}
		}
		if j.Archive != nil {
			if e := rememberUploadAnchor(ctx, q, j, m.ID, m.Checksum, w.anchor); e != nil {
				return nil, counts, "", e
			}
		}
	}
	for _, s := range dispositions {
		switch s {
		case "protected":
			counts.Protected++
		case "unchanged":
			counts.Unchanged++
		case "updated":
			counts.Updated++
		case "inserted":
			counts.Inserted++
		}
	}
	return ids, counts, "", nil
}

func alreadySavedUploadCard(origins []uploadOrigin, m Memory, h uploadAnchor, l uploadarchive.Location) bool {
	for _, origin := range origins {
		old := origin.m
		if old.SourcePath != m.SourcePath {
			continue
		}
		if origin.anchor.Section != "" && h.Section != "" && origin.anchor.Section != h.Section {
			continue
		}
		sameSource := old.SourceEvidence != "" && (strings.Contains(m.SourceEvidence, old.SourceEvidence) || strings.Contains(old.SourceEvidence, m.SourceEvidence))
		if !origin.deleted && (old.Content == m.Content || sameSource && old.Title == m.Title) {
			return true
		}
		if origin.deleted {
			if origin.anchor.Quote == "" {
				return true
			}
			if origin.anchor.Section == h.Section && (origin.anchor.Quote == h.Quote || (origin.anchor.Unit != "" && origin.anchor.Unit == h.Unit)) {
				return true
			}
			if origin.protectedUnit.End > 0 && origin.protectedUnit.Start < l.End && l.Start < origin.protectedUnit.End {
				return true
			}
			if score, _ := originMatch(origin, m, h, l); score > 0 {
				return true
			}
			continue
		}
		if old.ManuallyEdited && (old.SourceEvidence == "" || sameSource) {
			return true
		}
	}
	return false
}
