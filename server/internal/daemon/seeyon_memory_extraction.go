package daemon

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Each heartbeat offers IDs without leasing them. Claim one at a time so slow
// model calls never consume the lease of the next job in the batch.
const extractionBatchSize = 3

type extractionSlot struct {
	mu         sync.Mutex
	active     string
	waiting    []extractionBatch
	cooldown   map[string]time.Time
	lastUpload bool
}

type extractionBatch struct {
	ctx            context.Context
	runtimeID      string
	tasks, uploads []string
}

func (d *Daemon) startMemoryExtraction(ctx context.Context, runtimeID string, tasks, uploads []string) {
	if ctx.Err() != nil || len(tasks)+len(uploads) == 0 {
		return
	}
	rt := d.findRuntime(runtimeID)
	if rt == nil || rt.ProfileID != "" {
		return
	}
	batch := extractionBatch{
		ctx: ctx, runtimeID: runtimeID,
		tasks:   tasks[:min(len(tasks), extractionBatchSize)],
		uploads: uploads[:min(len(uploads), extractionBatchSize)],
	}
	slot := &d.extraction
	slot.mu.Lock()
	defer slot.mu.Unlock()
	for id, until := range slot.cooldown {
		if !time.Now().Before(until) {
			delete(slot.cooldown, id)
		}
	}
	if slot.active == runtimeID || !slot.cooldown[runtimeID].IsZero() {
		return
	}
	if slot.active == "" {
		slot.active = runtimeID
		go d.runExtractionBatches(batch)
		return
	}
	// Retain at most the latest heartbeat for each waiting runtime. FIFO across
	// runtimes prevents a busy provider from monopolizing the shared daemon.
	for i := range slot.waiting {
		if slot.waiting[i].runtimeID == runtimeID {
			slot.waiting[i] = batch
			return
		}
	}
	slot.waiting = append(slot.waiting, batch)
}

func (d *Daemon) runExtractionBatches(batch extractionBatch) {
	slot := &d.extraction
	for {
		rt := d.findRuntime(batch.runtimeID)
		for i := 0; i < extractionBatchSize && rt != nil && batch.ctx.Err() == nil && len(batch.tasks)+len(batch.uploads) > 0; i++ {
			upload := len(batch.uploads) != 0 && (len(batch.tasks) == 0 || !slot.lastUpload)
			var id string
			if upload {
				id, batch.uploads = batch.uploads[0], batch.uploads[1:]
			} else {
				id, batch.tasks = batch.tasks[0], batch.tasks[1:]
			}
			if _, err := uuid.Parse(id); err != nil {
				continue
			}
			slot.lastUpload = upload
			if wait := d.extractMemory(batch.ctx, *rt, id, upload); wait > 0 {
				slot.mu.Lock()
				if slot.cooldown == nil {
					slot.cooldown = make(map[string]time.Time)
				}
				slot.cooldown[batch.runtimeID] = time.Now().Add(wait)
				slot.mu.Unlock()
				break
			}
		}
		slot.mu.Lock()
		if len(slot.waiting) == 0 {
			slot.active = ""
			slot.mu.Unlock()
			return
		}
		batch = slot.waiting[0]
		slot.waiting[0] = extractionBatch{}
		slot.waiting = slot.waiting[1:]
		slot.active = batch.runtimeID
		slot.mu.Unlock()
	}
}

// Older servers do not advertise a coverage review budget. Keep their 8-minute
// cap; the caller also clamps this budget to the lease minus the report window.
func archiveModelBudget(seconds int, detailed bool) time.Duration {
	limit := 30 * 60
	if detailed {
		limit = protocol.MaxDetailedReviewSeconds
	}
	return time.Duration(min(max(seconds, 8*60), limit)) * time.Second
}

func (d *Daemon) extractMemory(ctx context.Context, rt Runtime, id string, upload bool) time.Duration {
	channel := "memory-extractions"
	if upload {
		channel = "upload-extractions"
	}
	base := "/api/daemon/runtimes/" + url.PathEscape(rt.ID) + "/" + channel + "/" + url.PathEscape(id)
	var cmd protocol.MemoryExtractionCommand
	if err := d.client.postJSON(ctx, base+"/claim", struct{}{}, &cmd); err != nil {
		return 0
	}
	if cmd.ID != id || cmd.ClaimToken == "" {
		return 0
	}
	reportWindow := 5 * time.Second
	leaseEnd := time.UnixMilli(cmd.ExpiresAt)
	archive := upload && cmd.Archive != nil
	detailedDocument := upload && cmd.DocumentName != ""
	longReview := archive || detailedDocument
	if longReview {
		// The server may spend 20 seconds verifying the cited files after it
		// obtains the DB locks. Allow two normal 30-second HTTP attempts plus
		// backoff, but leave a small margin before the server expires the lease.
		reportWindow = 65 * time.Second
		leaseEnd = leaseEnd.Add(-2 * time.Second)
	}
	result := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken}
	provider, ok := d.backgroundExtractionProvider(ctx, rt.Provider, d.agentVersion(rt.Provider))
	ok = ok && hmac.Equal([]byte(cmd.Route), []byte(provider.route()))
	if ok && provider.catalog != nil {
		provider, ok = provider.catalog.selectModel(strings.TrimSpace(cmd.Model))
		cmd.Model = "" // The registered Pi selector resolves to the gateway's model ID.
	}
	var retryAfterMu sync.Mutex
	var retryAfter time.Duration
	var quotaLimited bool
	provider.deferQuota = cmd.QuotaBackoff
	provider.observeFailure = func(failure *extractionProviderFailure) {
		retryAfterMu.Lock()
		quotaLimited = quotaLimited || failure.quotaLimited()
		retryAfter = max(retryAfter, failure.RetryAfter)
		retryAfterMu.Unlock()
	}
	retrySeconds := func() int {
		retryAfterMu.Lock()
		wait := retryAfter
		retryAfterMu.Unlock()
		if wait <= 0 {
			return 0
		}
		return min(3600, int((wait+time.Second-1)/time.Second))
	}
	if d.logger != nil {
		provider.observeSourceRecheck = func(r sourceRecheckReceipt) {
			d.logger.Info("source-only upload review", "job_id", id, "submitted", r.Submitted, "accepted", r.Accepted, "confirmed", r.Confirmed)
		}
	}
	if !ok || ((strings.TrimSpace(cmd.Model) == "" || cmd.Model == "default") && provider.model == "") {
		result.ErrorCode = "route_changed"
	} else {
		budget := 90 * time.Second
		if upload {
			// Leave room for a bounded report retry after generating the lessons.
			budget = 3 * time.Minute
			if longReview {
				budget = archiveModelBudget(cmd.ArchiveReviewSeconds, cmd.DetailedReview)
			}
		}
		until := time.Now().Add(budget)
		if expires := leaseEnd.Add(-reportWindow); expires.Before(until) {
			until = expires
		}
		run, done := context.WithDeadline(ctx, until)
		var candidates []protocol.MemoryExtractionCandidate
		var err error
		if archive {
			if cmd.Source != "" || cmd.DocumentName != "" {
				err = errExtractionModel
			} else {
				candidates, result.ArchiveCoverage, err = provider.extractCoveredArchive(run, cmd)
			}
		} else if upload {
			candidates, err = provider.extractUpload(run, cmd)
		} else {
			candidates, err = provider.extract(run, cmd)
		}
		done()
		switch {
		case ctx.Err() != nil:
			return 0 // The bounded server lease recovers daemon shutdown.
		case err != nil:
			if !upload && d.logger != nil {
				reason, status := "invalid_response", 0
				var failure *extractionProviderFailure
				if errors.As(err, &failure) {
					reason, status = failure.Kind, failure.Status
				} else if errors.Is(err, context.DeadlineExceeded) {
					reason = "timeout"
				}
				d.logger.Warn("background memory extraction failed", "job_id", id, "provider_result", reason, "http_status", status)
			}
			var archiveErr *archiveRunError
			if errors.As(err, &archiveErr) && d.logger != nil {
				log := d.logger
				var upstream *extractionProviderFailure
				if errors.As(err, &upstream) {
					log = log.With("provider_result", upstream.Kind)
					if upstream.Status > 0 {
						log = log.With("http_status", upstream.Status)
					}
					if upstream.Attempts > 0 {
						log = log.With("provider_attempts", upstream.Attempts)
					}
				}
				log.Warn("archive extraction failed", "job_id", id, "stage", archiveErr.stage,
					"model_turns", archiveErr.turns, "opened_documents", archiveErr.opened, "proposed_entries", archiveErr.candidates)
			}
			result.ErrorCode = "model_failed"
			// Older servers cannot interpret a coverage-specific terminal report.
			if longReview && cmd.ArchiveReviewSeconds > 0 && errors.Is(err, archiveResultLimit) {
				result.ErrorCode = "memory_limit_exceeded"
				if cmd.ArchiveResultLimit > 100 {
					result.ErrorCode = "memory_library_limit_exceeded"
				}
			}
			if longReview && cmd.ArchiveResultLimit > 100 && errors.Is(err, archiveReviewFailure("proposal_budget")) {
				result.ErrorCode = "memory_storage_budget_exceeded"
			}
			if result.ErrorCode == "model_failed" {
				result.RetryAfterSeconds = retrySeconds()
			}
		default:
			result.Candidates = candidates
			result.SourceSpans = archive && cmd.SourceSpans
			result.DocumentReviewed = detailedDocument
			if result.ArchiveCoverage != nil && len(result.ArchiveCoverage.Pending) > 0 {
				result.RetryAfterSeconds = retrySeconds()
			}
		}
	}
	var cooldown time.Duration
	if cmd.QuotaBackoff && quotaLimited {
		seconds := retrySeconds()
		if seconds == 0 {
			seconds = 300
		}
		cooldown = time.Duration(seconds) * time.Second
		if result.ErrorCode == "model_failed" {
			result.ErrorCode = "quota_deferred"
			result.RetryAfterSeconds = seconds
		} else if result.ErrorCode == "" && result.ArchiveCoverage != nil && len(result.ArchiveCoverage.Pending) > 0 {
			result.QuotaDeferred = true
			result.RetryAfterSeconds = seconds
		}
	}
	if longReview && cmd.ArchiveResultLimit > 100 {
		wire, e := json.Marshal(result)
		if e != nil || len(wire) > protocol.MaxArchiveReportBytes {
			result = protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, ErrorCode: "memory_storage_budget_exceeded"}
		}
	}
	reportBy := time.Now().Add(reportWindow)
	if longReview && leaseEnd.Before(reportBy) {
		reportBy = leaseEnd
	}
	ack, stop := context.WithDeadline(context.WithoutCancel(ctx), reportBy)
	defer stop()
	_ = d.client.postJSONWithRetry(ack, base+"/report", result, nil, []time.Duration{250 * time.Millisecond, time.Second})
	return cooldown
}
