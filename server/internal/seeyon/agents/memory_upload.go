package agents

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const maxPendingUploadBatches = 128

var uploadReaders = make(chan struct{}, 16)

func (s *Service) registerMemoryUploadRoutes(r chi.Router) {
	r.Get("/memory/uploads", s.listMemoryUploads)
	r.Get("/memory/uploads/requests/{requestID}", s.listMemoryUploads)
	r.Post("/memory/uploads", s.createMemoryUpload)
	r.Post("/memory/uploads/{id}/retry", s.retryMemoryUpload)
	r.Delete("/memory/uploads/{id}", s.discardMemoryUpload)
}

type uploadInput struct {
	agent, request, filename, content string
	raw                               []byte
}

// Bound simultaneous uploads retaining their source bytes during
// database backpressure. Independent users can still enqueue concurrently.
func acquireUploadSlot(ctx context.Context) error {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case uploadReaders <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return problem(429, "memory_upload_busy")
	}
}

func readUpload(w http.ResponseWriter, r *http.Request) (uploadInput, error) {
	var in uploadInput
	r.Body = http.MaxBytesReader(w, r.Body, maxMemoryUploadBytes+64<<10)
	reader, err := r.MultipartReader()
	if err != nil {
		return in, problem(400, "memory_upload_invalid")
	}
	seen := map[string]bool{}
	for {
		part, e := reader.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil {
			return in, uploadReadError(e)
		}
		name := part.FormName()
		if seen[name] {
			return in, problem(400, "memory_upload_invalid")
		}
		seen[name] = true
		switch name {
		case "file":
			_, params, e := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
			if e != nil || params["filename"] == "" {
				return in, problem(400, "memory_upload_invalid")
			}
			in.filename = params["filename"]
			in.raw, e = io.ReadAll(io.LimitReader(part, maxMemoryUploadBytes+1))
			if e != nil {
				return in, uploadReadError(e)
			}
			if len(in.raw) > maxMemoryUploadBytes {
				return in, problem(413, "memory_upload_too_large")
			}
		case "agent_id", "request_id":
			value, e := io.ReadAll(io.LimitReader(part, 80))
			if e != nil {
				return in, uploadReadError(e)
			}
			if part.FileName() != "" || !validID(string(value)) {
				return in, problem(400, "invalid_id")
			}
			if name == "agent_id" {
				in.agent = canonicalMemoryID(string(value))
			} else {
				in.request = canonicalMemoryID(string(value))
			}
		default:
			return in, problem(400, "memory_upload_invalid")
		}
	}
	if len(seen) != 3 {
		return in, problem(400, "memory_upload_invalid")
	}
	if finding := ScanText(in.filename); finding != "" {
		return in, problem(400, "private_content_detected")
	}
	in.content, err = parseMemoryUpload(in.filename, in.raw)
	return in, err
}
func uploadReadError(err error) error {
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return problem(413, "memory_upload_too_large")
	}
	return problem(400, "memory_upload_invalid")
}
func uploadGuard(ctx context.Context, q *db.Queries, a Actor, agent string) error {
	if !validID(agent) {
		return problem(400, "invalid_id")
	}
	_, err := q.SeeyonUploadGuard(ctx, db.SeeyonUploadGuardParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: agent})
	return translateStoreError(err)
}

// Jobs and runtime receipts belong to the agent's library; authorization
// always uses the real HTTP caller before selecting that storage namespace.
func uploadLibrary(ctx context.Context, q *db.Queries, caller Actor, agent string, write bool) (Actor, error) {
	access, err := maintenanceAccess(ctx, q, caller, agent, write)
	if err != nil {
		return Actor{}, err
	}
	library := Actor{WorkspaceID: caller.WorkspaceID, UserID: access.OwnerID}
	if err = uploadGuard(ctx, q, library, agent); err != nil {
		return Actor{}, err
	}
	return library, nil
}
func (s *Service) listMemoryUploads(w http.ResponseWriter, r *http.Request) {
	store, a, ok := s.maintenanceStore(w, r)
	if !ok {
		return
	}
	q := db.New(store.Pool)
	agent := canonicalMemoryID(r.URL.Query().Get("agent_id"))
	library, err := uploadLibrary(r.Context(), q, a, agent, false)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if request := chi.URLParam(r, "requestID"); request != "" {
		id := canonicalMemoryID(request)
		if !validID(id) {
			failHTTP(w, problem(400, "invalid_id"))
			return
		}
		rows, err := q.SeeyonUploadRequest(r.Context(), db.SeeyonUploadRequestParams{WorkspaceID: a.WorkspaceID, OwnerID: library.UserID, AgentID: agent, RequestID: id})
		if err != nil {
			failHTTP(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		respond(w, 200, map[string]any{"items": visibleUploadedJobs(rows)})
		return
	}
	rows, err := q.SeeyonUploadList(r.Context(), db.SeeyonUploadListParams{WorkspaceID: a.WorkspaceID, OwnerID: library.UserID, AgentID: agent})
	if err != nil {
		failHTTP(w, err)
		return
	}
	items := make([]db.SeeyonMemoryUploadInfo, 0, len(rows))
	for _, v := range rows {
		items = append(items, v.SeeyonMemoryUploadInfo)
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, map[string]any{"items": items})
}
func (s *Service) createMemoryUpload(w http.ResponseWriter, r *http.Request) {
	store, a, ok := s.maintenanceStore(w, r)
	if !ok {
		return
	}
	if err := acquireUploadSlot(r.Context()); err != nil {
		w.Header().Set("Retry-After", "2")
		failHTTP(w, err)
		return
	}
	defer func() { <-uploadReaders }()
	in, err := readUpload(w, r)
	if err != nil {
		failHTTP(w, err)
		return
	}
	items, err := store.enqueueUpload(r.Context(), a, in)
	if err != nil {
		failHTTP(w, err)
		return
	}
	slog.InfoContext(r.Context(), "agent experience upload accepted", "workspace_id", a.WorkspaceID, "agent_id", in.agent, "user_id", a.UserID, "request_id", in.request)
	s.wakeUpload(r.Context(), db.New(store.Pool), a, in.agent)
	respond(w, http.StatusAccepted, map[string]any{"items": items})
}
func (s *Service) wakeUpload(ctx context.Context, q *db.Queries, a Actor, agent string) {
	if s.WakeUploadExtractions != nil {
		access, err := maintenanceAccess(ctx, q, a, agent, false)
		if err != nil {
			return
		}
		t, err := q.SeeyonUploadTarget(ctx, db.SeeyonUploadTargetParams{WorkspaceID: a.WorkspaceID, OwnerID: access.OwnerID, AgentID: agent})
		if err == nil {
			s.WakeUploadExtractions(t.RuntimeID)
		}
	}
}
func (s *Store) enqueueUpload(ctx context.Context, caller Actor, in uploadInput) ([]db.SeeyonMemoryUploadInfo, error) {
	var snap uploadSourceSnapshot
	isArchive := isUploadArchive(in.filename)
	if isArchive {
		var err error
		snap, err = snapshotUpload(ctx, in.raw)
		if err != nil {
			return nil, err
		}
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	a, err := uploadLibrary(ctx, q, caller, in.agent, true)
	if err != nil {
		return nil, err
	}
	// One uploader's parallel requests share quota and idempotency bookkeeping.
	// Distinct users and workspaces acquire independent locks.
	if err = q.SeeyonMemoryScopeLock(ctx, strings.Join([]string{"memory-upload", a.WorkspaceID, a.UserID}, ":")); err != nil {
		return nil, err
	}
	sourceKey := ""
	detailRequested := false
	if isArchive {
		detailRequested, err = q.SeeyonUploadSupportsDetailReview(ctx, db.SeeyonUploadSupportsDetailReviewParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent})
		if err != nil {
			return nil, err
		}
		sourceKey, err = sourceForUpload(ctx, q, a, in, snap)
		if err != nil {
			return nil, err
		}
		if err = lockUploadSource(ctx, q, a, in.agent, sourceKey); err != nil {
			return nil, err
		}
	}
	req := db.SeeyonUploadRequestParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, RequestID: in.request}
	existing, err := q.SeeyonUploadRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	fingerprint := Digest([]byte(in.filename + "\x00" + Digest(in.raw)))
	if len(existing) == 0 {
		// A new selection (or a second tab) has a fresh transport ID. Reuse
		// the active batch before checking capacity or allocating AI work.
		match, e := q.SeeyonUploadByFingerprint(ctx, db.SeeyonUploadByFingerprintParams{
			WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, Fingerprint: fingerprint, SourceKey: sourceKey, DetailRequested: detailRequested,
		})
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return nil, e
		}
		if e == nil && match.NeedsReview.Bool {
			// A new selection authorizes one full review of an older completion.
			// Pin its original citations before queueing; the old transport ID
			// still replays the old receipt. The upload/source locks serialize tabs.
			oldReq := req
			oldReq.RequestID = match.RequestID
			prior, e := q.SeeyonUploadRequest(ctx, oldReq)
			if e != nil {
				return nil, e
			}
			if len(prior) == 1 {
				if e = backfillUploadSource(ctx, q, a, in, snap, sourceKey, prior[0].SeeyonMemoryUploadInfo); e != nil {
					return nil, e
				}
			}
		} else if e == nil {
			if err = q.SeeyonUploadAlias(ctx, db.SeeyonUploadAliasParams{
				WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, RequestID: in.request, CanonicalRequest: match.RequestID,
			}); err != nil {
				return nil, err
			}
			req.RequestID = match.RequestID
			existing, err = q.SeeyonUploadRequest(ctx, req)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(existing) > 0 {
		if existing[0].Fingerprint != fingerprint {
			return nil, problem(409, "memory_upload_request_conflict")
		}
		if isArchive && len(existing) == 1 {
			if err = backfillUploadSource(ctx, q, a, in, snap, sourceKey, existing[0].SeeyonMemoryUploadInfo); err != nil {
				return nil, err
			}
		}
	} else {
		count, e := q.SeeyonUploadOpenCount(ctx, db.SeeyonUploadOpenCountParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID})
		if e != nil {
			return nil, e
		}
		if int(count) >= maxPendingUploadBatches {
			return nil, problem(429, "memory_upload_queue_full")
		}
		target, e := q.SeeyonUploadTarget(ctx, db.SeeyonUploadTargetParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, RequireArchive: isUploadArchive(in.filename)})
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return nil, e
		}
		job := db.SeeyonUploadEnqueueParams{
			ID: NewID(), WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, RequestID: in.request,
			Fingerprint: fingerprint, Filename: in.filename, Content: in.content, SourceKey: sourceKey, DetailRequested: detailRequested,
			RuntimeID: target.RuntimeID, DaemonID: target.DaemonID, Route: target.Route, Model: target.Model,
		}
		if isUploadArchive(in.filename) {
			job.Archive = in.raw
		}
		if err = q.SeeyonUploadEnqueue(ctx, job); err != nil {
			return nil, err
		}
		if isArchive {
			j := db.SeeyonMemoryUpload{ID: job.ID, WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, SourceKey: sourceKey, DetailRequested: detailRequested, Filename: in.filename, Path: in.filename, Archive: in.raw}
			if err = trackUpload(ctx, q, j); err != nil {
				return nil, err
			}
			if err = q.SeeyonUploadSupersede(ctx, db.SeeyonUploadSupersedeParams{WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, AgentID: in.agent, SourceKey: sourceKey, ID: j.ID}); err != nil {
				return nil, err
			}
			plan, e := uploadDelta(ctx, q, j, snap)
			if e != nil {
				return nil, e
			}
			if plan.Delta != nil && len(plan.Delta.Paths) == 0 {
				ids, reason, e := saveUploadRevision(ctx, q, j, snap, plan, nil)
				if e != nil {
					return nil, e
				}
				if reason != "" {
					return nil, problem(409, reason)
				}
				if e = storeCoverageCounts(ctx, q, j.ID, coverageCounts{}); e != nil {
					return nil, e
				}
				if e = q.SeeyonUploadFinish(ctx, db.SeeyonUploadFinishParams{ID: j.ID, Status: "completed", Ids: ids}); e != nil {
					return nil, e
				}
			}
		}
		existing, err = q.SeeyonUploadRequest(ctx, req)
		if err != nil {
			return nil, err
		}
	}
	items := visibleUploadedJobs(existing)
	if len(items) == 0 {
		return nil, problem(410, "memory_upload_removed")
	}
	return items, tx.Commit(ctx)
}

func visibleUploadedJobs(rows []db.SeeyonUploadRequestRow) []db.SeeyonMemoryUploadInfo {
	items := make([]db.SeeyonMemoryUploadInfo, 0, len(rows))
	for _, v := range rows {
		if v.SeeyonMemoryUploadInfo.ErrorCode == "discarded" {
			continue
		}
		items = append(items, v.SeeyonMemoryUploadInfo)
	}
	return items
}

func (s *Service) retryMemoryUpload(w http.ResponseWriter, r *http.Request) {
	store, a, ok := s.maintenanceStore(w, r)
	if !ok {
		return
	}
	agent, id := canonicalMemoryID(r.URL.Query().Get("agent_id")), canonicalMemoryID(chi.URLParam(r, "id"))
	if !validID(id) {
		failHTTP(w, problem(400, "invalid_id"))
		return
	}
	var expected pgtype.Timestamptz
	if r.URL.Query().Has("expected_updated_at") {
		at, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("expected_updated_at"))
		if err != nil {
			failHTTP(w, problem(400, "invalid_request"))
			return
		}
		expected = pgtype.Timestamptz{Time: at, Valid: true}
	}
	ctx := r.Context()
	tx, err := store.Pool.Begin(ctx)
	if err != nil {
		failHTTP(w, err)
		return
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	library, err := uploadLibrary(ctx, q, a, agent, true)
	if err != nil {
		failHTTP(w, err)
		return
	}
	_, err = q.SeeyonUploadRetry(ctx, db.SeeyonUploadRetryParams{WorkspaceID: a.WorkspaceID, OwnerID: library.UserID, AgentID: agent, ID: id, ExpectedUpdate: expected})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		failHTTP(w, err)
		return
	}
	job, err := q.SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: a.WorkspaceID, OwnerID: library.UserID, AgentID: agent, ID: id})
	if err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	if job.ErrorCode == "source_superseded" {
		failHTTP(w, problem(409, job.ErrorCode))
		return
	}
	if job.ErrorCode == "discarded" {
		failHTTP(w, problem(410, "memory_upload_removed"))
		return
	}
	if err = tx.Commit(ctx); err != nil {
		failHTTP(w, err)
		return
	}
	if job.Status == "queued" {
		s.wakeUpload(ctx, db.New(store.Pool), a, agent)
	}
	respond(w, 200, job)
}

func (s *Service) discardMemoryUpload(w http.ResponseWriter, r *http.Request) {
	store, a, ok := s.maintenanceStore(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	agent, id := canonicalMemoryID(r.URL.Query().Get("agent_id")), canonicalMemoryID(chi.URLParam(r, "id"))
	if !validID(id) {
		failHTTP(w, problem(400, "invalid_id"))
		return
	}
	tx, err := store.Pool.Begin(ctx)
	if err != nil {
		failHTTP(w, err)
		return
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	library, err := uploadLibrary(ctx, q, a, agent, true)
	if err != nil {
		failHTTP(w, err)
		return
	}
	n, err := q.SeeyonDiscardUpload(ctx, db.SeeyonDiscardUploadParams{WorkspaceID: a.WorkspaceID, OwnerID: library.UserID, AgentID: agent, ID: id})
	if err != nil {
		failHTTP(w, err)
		return
	}
	if n == 0 {
		info, e := q.SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: a.WorkspaceID, OwnerID: library.UserID, AgentID: agent, ID: id})
		if e != nil {
			failHTTP(w, translateStoreError(e))
			return
		}
		if info.ErrorCode != "discarded" {
			failHTTP(w, problem(409, "memory_upload_not_discardable"))
			return
		}
	}
	if err = tx.Commit(ctx); err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, map[string]bool{"deleted": true})
}
