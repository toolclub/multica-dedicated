package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const memorySyncPath = ".agents/multica/memory"

// Reviewed workspace-compose readers from toolkit commits d30101a and 47faa47.
// A version number alone cannot establish the reader in an uploaded capsule.
const memoryLibraryReaderSHA256 = "09466d41b92e9223550e217d7c653b4e5d97cf56d8e3de349e4f9c9cc59a19ce"
const previousMemoryLibraryReaderSHA256 = "fe26fac82210f30fc8a5e8072c8ec2ad68ff17c2800221f21bec5d3a3f92270e"

func memorySyncCompatibility(rt db.AgentRuntime, b *Binding) string {
	if !workspaceFileSupported(rt) || !memorySyncSupported(rt) {
		return "runtime_upgrade_required"
	}
	if b.Generation == "" && b.MemoryReaderSHA256 != memoryLibraryReaderSHA256 && b.MemoryReaderSHA256 != previousMemoryLibraryReaderSHA256 {
		return "workspace_compose_upgrade_required"
	}
	return ""
}

type memorySyncInput struct {
	ExpectedBindingKey string `json:"expected_binding_key,omitempty"`
	AgentID            string `json:"agent_id"`
	RequestID          string `json:"request_id"`
}

type memorySyncState struct {
	BindingKey        string              `json:"binding_key"`
	AgentID           string              `json:"agent_id"`
	RuntimeID         string              `json:"runtime_id"`
	LocalRoot         string              `json:"local_root"`
	Supported         bool                `json:"supported"`
	Reason            string              `json:"reason"`
	Status            string              `json:"status"`
	DesiredChecksum   string              `json:"desired_checksum"`
	ConfirmedChecksum string              `json:"confirmed_checksum"`
	ConfirmedAt       string              `json:"confirmed_at"`
	OperationID       string              `json:"operation_id,omitempty"`
	ErrorCode         string              `json:"error_code,omitempty"`
	Entries           []agentmemory.Entry `json:"entries"`
}

func memorySyncSupported(rt db.AgentRuntime) bool {
	var metadata struct {
		Capabilities []string `json:"capabilities"`
	}
	if json.Unmarshal(rt.Metadata, &metadata) != nil {
		return false
	}
	for _, capability := range metadata.Capabilities {
		if capability == protocol.SeeyonMemorySyncCapability {
			return true
		}
	}
	return false
}

// Previously, verified experiences beyond the active count limit were stored as searchable.
func portableMemoryEnabled(m Memory) bool {
	return m.Status == "active" || m.Status == "searchable" && m.Scope == "agent" &&
		(m.SourceType == "upload" || m.SourceType == "auto_extracted") && m.Kind == "experience" && m.LoadMode == "on_demand"
}

func portableSyncCapability(count int) string {
	switch {
	case count > agentmemory.PreviousPortableEntries:
		return agentmemory.ExpandedPortableLibraryCapability
	case count > agentmemory.MaxEntries:
		return agentmemory.LargeMemoryLibraryCapability
	default:
		return protocol.SeeyonMemorySyncCapability
	}
}

// libraryMemory captures the full authorized library. Task selection remains a
// separate projection: syncing files never makes scoped guidance universally applicable.
func (s *Service) libraryMemory(ctx context.Context, a Actor, agent, request, root string, metadataOnly bool) (*agentmemory.Bundle, string, error) {
	bundle, checksum, err := s.captureLibraryMemory(ctx, a, agent, request, root, metadataOnly)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "40001" {
		// A concurrent lazy import can win after this snapshot starts. Re-read
		// in a fresh snapshot so first access does not depend on who polled first.
		return s.captureLibraryMemory(ctx, a, agent, request, root, metadataOnly)
	}
	return bundle, checksum, err
}

func (s *Service) captureLibraryMemory(ctx context.Context, a Actor, agent, request, root string, metadataOnly bool) (*agentmemory.Bundle, string, error) {
	p, err := s.fileHost()
	if err != nil {
		return nil, "", err
	}
	tx, err := p.Store.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	var capturedAt time.Time
	if !metadataOnly {
		capture, e := q.SeeyonMemorySyncCapture(ctx)
		if e != nil {
			return nil, "", e
		}
		capturedAt = capture.Time
	}
	scope, err := resolveMemoryScope(ctx, q, a, "", agent)
	if err != nil {
		return nil, "", err
	}
	if metadataOnly {
		if scope.ListingID != "" {
			public, e := resolveMemoryScope(ctx, q, a, scope.ListingID, "")
			if e != nil {
				return nil, "", e
			}
			if e = importMemory(ctx, q, a, public); e != nil {
				return nil, "", e
			}
		}
		hidden, e := hiddenActorProjects(ctx, q, a)
		if e != nil {
			return nil, "", e
		}
		rows, e := q.SeeyonMemorySyncFingerprints(ctx, db.SeeyonMemorySyncFingerprintsParams{HiddenProjectIds: hidden.Param(), OwnerID: a.UserID, RelativeProject: relativeProject.String(), WorkspaceID: a.WorkspaceID, AgentID: agent, ListingID: scope.ListingID})
		if e != nil {
			return nil, "", e
		}
		fingerprints := make([]string, 0, len(rows))
		for _, row := range rows {
			fingerprints = append(fingerprints, row.ID+":"+row.Checksum)
		}
		raw, _ := json.Marshal(fingerprints)
		if e = tx.Commit(ctx); e != nil {
			return nil, "", e
		}
		return nil, agentmemory.Digest(string(raw)), nil
	}
	entries, err := listMemoryScope(ctx, q, a, scope)
	if err != nil {
		return nil, "", err
	}
	if scope.ListingID != "" {
		public, e := resolveMemoryScope(ctx, q, a, scope.ListingID, "")
		if e != nil {
			return nil, "", e
		}
		inherited, e := listMemoryScope(ctx, q, a, public)
		if e != nil {
			return nil, "", e
		}
		entries = append(inherited, entries...)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	fingerprints := []string{}
	bundle := &agentmemory.Bundle{Format: agentmemory.Format, AgentID: agent, WorkspaceID: a.WorkspaceID, TaskID: request, Root: root, CapturedAt: capturedAt.UTC().Format(time.RFC3339Nano), Entries: []agentmemory.Entry{}}
	for _, m := range entries {
		if !portableMemoryEnabled(m) || unlocatedAutoExperience(m) {
			continue
		}
		fingerprints = append(fingerprints, m.ID+":"+m.Checksum)
		bundle.Entries = append(bundle.Entries, portableMemoryEntry(m))
	}
	if len(bundle.Entries) > agentmemory.MaxPortableEntries {
		return nil, "", problem(409, "memory_limit_exceeded")
	}
	if !agentmemory.IndexFitsWorkspaceReader(*bundle) {
		return nil, "", problem(409, "memory_storage_budget_exceeded")
	}
	bundle.Seal()
	if err = agentmemory.ValidateLibrary(*bundle, a.WorkspaceID, agent, request); err != nil {
		return nil, "", problem(409, "invalid_memory")
	}
	raw, _ := json.Marshal(fingerprints)
	if err := tx.Commit(ctx); err != nil {
		return nil, "", err
	}
	return bundle, agentmemory.Digest(string(raw)), nil
}

func (s *Service) memorySyncState(w http.ResponseWriter, r *http.Request) {
	_, a, ok := s.memoryStore(w, r)
	if !ok {
		return
	}
	id := canonicalMemoryID(r.URL.Query().Get("agent_id"))
	state := memorySyncState{AgentID: id, Status: "pending", Entries: []agentmemory.Entry{}}
	b, rt, err := s.fileTarget(r.Context(), a, id, false)
	if err != nil {
		var api *APIError
		if errors.As(err, &api) && api.Code == "workspace_binding_missing" {
			state.Status = "unsupported"
			state.Reason = api.Code
			respond(w, 200, state)
			return
		}
		failHTTP(w, err)
		return
	}
	state.BindingKey = workspaceBindingKey(b)
	state.RuntimeID = b.RuntimeID
	state.LocalRoot = b.LocalRoot
	_, state.DesiredChecksum, err = s.libraryMemory(r.Context(), a, id, NewID(), b.LocalRoot, true)
	if err != nil {
		failHTTP(w, err)
		return
	}
	state.Reason = memorySyncCompatibility(rt, b)
	state.Supported = state.Reason == ""
	if !state.Supported {
		state.Status = "unsupported"
	} else if rt.Status != "online" || !rt.LastSeenAt.Valid || time.Since(rt.LastSeenAt.Time) > 5*time.Minute {
		state.Reason = "runtime_offline"
	}
	p, _ := s.fileHost()
	completed, e := p.Queries.SeeyonMemorySyncLatestCompleted(r.Context(), db.SeeyonMemorySyncLatestCompletedParams{AgentID: id, WorkspaceID: a.WorkspaceID, OwnerID: a.UserID, IncludeEntries: r.URL.Query().Get("include_entries") == "true"})
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		failHTTP(w, e)
		return
	}
	if e == nil {
		var data workspaceFileData
		if json.Unmarshal(completed.Data, &data) == nil && data.MemorySync != nil && completed.RuntimeID == b.RuntimeID && completed.DaemonID == b.DaemonID && data.Root == b.LocalRoot && data.BindingGeneration == b.Generation {
			state.ConfirmedChecksum = data.MemoryChecksum
			state.ConfirmedAt = data.MemorySync.ConfirmedAt
			if data.MemoryBundle != nil {
				state.Entries = data.MemoryBundle.Entries
			}
			if state.Supported && state.DesiredChecksum == state.ConfirmedChecksum {
				state.Status = "synced"
			}
		}
	}
	latest, e := p.Queries.SeeyonMemorySyncLatest(r.Context(), db.SeeyonMemorySyncLatestParams{AgentID: id, WorkspaceID: a.WorkspaceID, OwnerID: a.UserID})
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		failHTTP(w, e)
		return
	}
	if e == nil && state.Supported {
		var data workspaceFileData
		if json.Unmarshal(latest.Data, &data) == nil && latest.RuntimeID == b.RuntimeID && latest.DaemonID == b.DaemonID && data.Root == b.LocalRoot && data.BindingGeneration == b.Generation {
			op := workspaceFileResponse(db.SeeyonWorkspaceFileOperation(latest), data)
			state.OperationID = op.ID
			state.ErrorCode = op.ErrorCode
			switch op.Status {
			case "pending", "running":
				state.Status = "syncing"
			case "expired":
				state.Status = "unconfirmed"
			case "failed":
				state.Status = "failed"
			}
		}
	}
	respond(w, 200, state)
}

func (s *Service) createMemorySync(w http.ResponseWriter, r *http.Request) {
	_, a, ok := s.memoryStore(w, r)
	if !ok {
		return
	}
	var input memorySyncInput
	if !decode(w, r, &input) {
		return
	}
	if !validID(input.AgentID) || !validID(input.RequestID) {
		failHTTP(w, problem(400, "invalid_memory_sync_request"))
		return
	}
	input.AgentID = canonicalMemoryID(input.AgentID)
	input.RequestID = canonicalMemoryID(input.RequestID)
	b, rt, err := s.fileTarget(r.Context(), a, input.AgentID, true)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if (b.Generation != "" || input.ExpectedBindingKey != "") && input.ExpectedBindingKey != workspaceBindingKey(b) {
		failHTTP(w, problem(409, "workspace_binding_changed"))
		return
	}
	if incompatibility := memorySyncCompatibility(rt, b); incompatibility != "" {
		failHTTP(w, problem(409, incompatibility))
		return
	}
	epoch, err := s.fileEpoch(r.Context(), a.UserID)
	if err != nil {
		failHTTP(w, problem(403, "workspace_file_authorization_revoked"))
		return
	}
	p, _ := s.fileHost()
	// A response lost after enqueue must not turn a retry into a second snapshot.
	existing, err := p.Queries.SeeyonWorkspaceFileGet(r.Context(), input.RequestID)
	if err == nil {
		var data workspaceFileData
		if json.Unmarshal(existing.Data, &data) != nil || existing.AgentID != input.AgentID || existing.OwnerID != a.UserID || existing.WorkspaceID != a.WorkspaceID || existing.RuntimeID != b.RuntimeID || existing.DaemonID != b.DaemonID || data.BindingGeneration != b.Generation || data.Root != b.LocalRoot || data.AuthorizationEpoch != epoch || data.Input.Action != "memory_sync" {
			failHTTP(w, problem(409, "workspace_file_request_conflict"))
			return
		}
		respond(w, 202, workspaceFileResponse(existing, data))
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		failHTTP(w, err)
		return
	}
	bundle, checksum, err := s.libraryMemory(r.Context(), a, input.AgentID, input.RequestID, b.LocalRoot, false)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if !workspaceRuntimeCapability(rt, portableSyncCapability(len(bundle.Entries))) {
		failHTTP(w, problem(409, "runtime_upgrade_required"))
		return
	}
	data := workspaceFileData{BindingGeneration: b.Generation, Input: workspaceFileInput{AgentID: input.AgentID, RequestID: input.RequestID, Action: "memory_sync", Path: memorySyncPath}, Root: b.LocalRoot, AuthorizationEpoch: epoch, MemoryBundle: bundle, MemoryChecksum: checksum}
	raw, _ := json.Marshal(data)
	row, err := p.Queries.SeeyonWorkspaceFileCreate(r.Context(), db.SeeyonWorkspaceFileCreateParams{ID: input.RequestID, OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, AgentID: input.AgentID, RuntimeID: b.RuntimeID, DaemonID: b.DaemonID, Data: raw})
	if err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	var stored workspaceFileData
	if json.Unmarshal(row.Data, &stored) != nil || row.OwnerID != a.UserID || row.WorkspaceID != a.WorkspaceID || row.AgentID != input.AgentID || row.RuntimeID != b.RuntimeID || row.DaemonID != b.DaemonID || stored.BindingGeneration != b.Generation || stored.Input != data.Input || stored.Root != data.Root || stored.AuthorizationEpoch != epoch {
		failHTTP(w, problem(409, "workspace_file_request_conflict"))
		return
	}
	if s.WakeWorkspaceFiles != nil {
		s.WakeWorkspaceFiles(b.RuntimeID)
	}
	respond(w, 202, workspaceFileResponse(row, stored))
}

func (s *Service) reportMemorySync(ctx context.Context, p *PlatformHost, row db.SeeyonWorkspaceFileOperation, data workspaceFileData, report protocol.WorkspaceFileReport) error {
	if report.Result != nil {
		return problem(400, "workspace_file_result_invalid")
	}
	status := "failed"
	if report.MemorySync != nil {
		result := report.MemorySync
		prefix := path.Join(data.Root, memorySyncPath, row.AgentID, "library", "runs", row.ID) + "/"
		if report.ErrorCode != "" || data.MemoryBundle == nil || result.Checksum != data.MemoryChecksum || !validMemorySyncIndex(result.IndexPath, prefix) {
			return problem(400, "workspace_file_result_invalid")
		}
		if _, err := time.Parse(time.RFC3339Nano, result.ConfirmedAt); err != nil {
			return problem(400, "workspace_file_result_invalid")
		}
		status = "completed"
	} else if report.ErrorCode == "" || len(report.ErrorCode) > 100 || strings.ContainsAny(report.ErrorCode, " /\\\n\r") {
		return problem(400, "workspace_file_result_invalid")
	}
	if row.Status == "completed" || row.Status == "failed" {
		if data.ErrorCode == report.ErrorCode && equalMemorySyncResult(data.MemorySync, report.MemorySync) {
			return nil
		}
		return problem(409, "workspace_file_result_changed")
	}
	data.MemorySync = report.MemorySync
	data.ErrorCode = report.ErrorCode
	raw, _ := json.Marshal(data)
	n, err := p.Queries.SeeyonWorkspaceFileComplete(ctx, db.SeeyonWorkspaceFileCompleteParams{ID: row.ID, ClaimToken: report.ClaimToken, Status: status, Data: raw})
	if err != nil {
		return err
	}
	if n != 1 {
		return problem(409, "workspace_file_result_changed")
	}
	return nil
}
func equalMemorySyncResult(a, b *protocol.MemorySyncResult) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func validMemorySyncIndex(index, prefix string) bool {
	if !strings.HasPrefix(index, prefix) || path.Clean(index) != index {
		return false
	}
	relative := strings.TrimPrefix(index, prefix)
	if relative == "index.md" {
		return true
	}
	parts := strings.Split(relative, "/")
	return len(parts) == 3 && parts[0] == "generations" && validID(parts[1]) && parts[2] == "index.md"
}
