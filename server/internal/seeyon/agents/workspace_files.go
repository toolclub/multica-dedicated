package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const MaxWorkspaceFileBytes = 64 << 10

type workspaceFileInput struct {
	ExpectedBindingKey string `json:"expected_binding_key,omitempty"`
	AgentID            string `json:"agent_id"`
	RequestID          string `json:"request_id"`
	Action             string `json:"action"`
	Path               string `json:"path"`
	ExpectedChecksum   string `json:"expected_checksum,omitempty"`
	Content            string `json:"content,omitempty"`
}

type workspaceFileData struct {
	ImportSummary      *memoryImportSummary          `json:"import_summary,omitempty"`
	ImportDigest       string                        `json:"import_digest,omitempty"`
	BindingGeneration  string                        `json:"binding_generation,omitempty"`
	MemoryBundle       *agentmemory.Bundle           `json:"memory_bundle,omitempty"`
	MemoryChecksum     string                        `json:"memory_checksum,omitempty"`
	MemorySync         *protocol.MemorySyncResult    `json:"memory_sync,omitempty"`
	Input              workspaceFileInput            `json:"input"`
	Root               string                        `json:"root"`
	AuthorizationEpoch string                        `json:"authorization_epoch"`
	Result             *protocol.WorkspaceFileResult `json:"result,omitempty"`
	ErrorCode          string                        `json:"error_code,omitempty"`
}

type WorkspaceFileOperation struct {
	ImportSummary *memoryImportSummary          `json:"import_summary,omitempty"`
	MemorySync    *protocol.MemorySyncResult    `json:"memory_sync,omitempty"`
	ID            string                        `json:"id"`
	AgentID       string                        `json:"agent_id"`
	RuntimeID     string                        `json:"runtime_id"`
	Path          string                        `json:"path"`
	Action        string                        `json:"action"`
	Status        string                        `json:"status"`
	ErrorCode     string                        `json:"error_code,omitempty"`
	Result        *protocol.WorkspaceFileResult `json:"result,omitempty"`
}

func (s *Service) registerWorkspaceFileRoutes(r chi.Router) {
	r.Put("/workspace-files/binding", s.setWorkspaceLink)
	r.Get("/workspace-files/options", s.workspaceFileOptions)
	r.Post("/workspace-files", s.createWorkspaceFile)
	r.Get("/workspace-files/{fileOperationID}", s.getWorkspaceFile)
}

func (s *Service) fileHost() (*PlatformHost, error) {
	p, ok := s.Host.(*PlatformHost)
	if !ok || p.Store == nil || p.Queries == nil {
		return nil, problem(503, "workspace_file_unavailable")
	}
	return p, nil
}

// fileTarget always resolves the actual binding, never a client-supplied root.
func (s *Service) fileTarget(ctx context.Context, actor Actor, agentID string, online bool) (*Binding, db.AgentRuntime, error) {
	t, err := s.workspaceTarget(ctx, actor, agentID)
	if err != nil {
		return nil, db.AgentRuntime{}, err
	}
	return t.authorizedBinding(actor, online)
}
func (t workspaceTarget) authorizedBinding(actor Actor, online bool) (*Binding, db.AgentRuntime, error) {
	b, rt := t.binding, t.runtime
	if b == nil {
		return nil, rt, problem(409, "workspace_binding_missing")
	}
	if !t.ownedRuntime || b.RuntimeID != util.UUIDToString(rt.ID) || b.DaemonID != rt.DaemonID.String || b.OwnerID != actor.UserID || b.WorkspaceID != actor.WorkspaceID {
		return nil, rt, problem(409, "workspace_binding_changed")
	}
	if online && (rt.Status != "online" || !rt.LastSeenAt.Valid || time.Since(rt.LastSeenAt.Time) > 5*time.Minute) {
		return nil, rt, problem(409, "runtime_offline")
	}
	return b, rt, nil
}

func workspaceFileSupported(rt db.AgentRuntime) bool {
	return workspaceRuntimeCapability(rt, protocol.SeeyonWorkspaceFilesCapability)
}

func workspaceRuntimeCapability(rt db.AgentRuntime, wanted string) bool {
	var metadata struct {
		Capabilities []string `json:"capabilities"`
	}
	if json.Unmarshal(rt.Metadata, &metadata) != nil {
		return false
	}
	for _, capability := range metadata.Capabilities {
		if capability == wanted {
			return true
		}
	}
	return false
}

func (s *Service) fileEpoch(ctx context.Context, user string) (string, error) {
	if s.AuthorizeWorkspaceFiles != nil {
		return s.AuthorizeWorkspaceFiles(ctx, user)
	}
	return "", nil
}

func (s *Service) workspaceFileOptions(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	id := canonicalMemoryID(r.URL.Query().Get("agent_id"))
	s.writeWorkspaceOptions(w, r, a, id)

}

func validateWorkspaceFileInput(input workspaceFileInput) error {
	if input.Action == "import_memory" && input.Path == protocol.WorkspaceMemoryEntriesPath && validID(input.AgentID) && validID(input.RequestID) && input.Content == "" && input.ExpectedChecksum == "" {
		return nil
	}
	if !validID(input.AgentID) || !validID(input.RequestID) || input.Path != "AGENTS.md" {
		return problem(400, "invalid_workspace_file_request")
	}
	if input.Action == "write" && sensitiveWorkspaceFile(input.Content) {
		return problem(400, "workspace_file_sensitive")
	}
	if input.Action == "read" {
		if input.Content != "" || input.ExpectedChecksum != "" {
			return problem(400, "invalid_workspace_file_request")
		}
		return nil
	}
	checksum, err := hex.DecodeString(input.ExpectedChecksum)
	if input.Action != "write" || err != nil || len(checksum) != sha256.Size || len(input.Content) > MaxWorkspaceFileBytes || strings.TrimSpace(input.Content) == "" || !utf8.ValidString(input.Content) || strings.ContainsRune(input.Content, 0) {
		return problem(400, "invalid_workspace_file_request")
	}
	return nil
}

func (s *Service) createWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	var input workspaceFileInput
	r.Body = http.MaxBytesReader(w, r.Body, 6*MaxWorkspaceFileBytes+4096)
	if !decode(w, r, &input) {
		return
	}
	if err := validateWorkspaceFileInput(input); err != nil {
		failHTTP(w, err)
		return
	}
	input.AgentID = canonicalMemoryID(input.AgentID)
	input.RequestID = canonicalMemoryID(input.RequestID)
	b, rt, err := s.fileTarget(r.Context(), a, input.AgentID, true)
	if err != nil {
		failHTTP(w, err)
		return
	}
	if (b.Generation != "" || input.ExpectedBindingKey != "" || input.Action == "import_memory") && input.ExpectedBindingKey != workspaceBindingKey(b) {
		failHTTP(w, problem(409, "workspace_binding_changed"))
		return
	}
	if !workspaceFileSupported(rt) || (input.Action == "import_memory" && !workspaceMemoryImportSupported(rt)) {
		failHTTP(w, problem(409, "runtime_upgrade_required"))
		return
	}
	epoch, err := s.fileEpoch(r.Context(), a.UserID)
	if err != nil {
		failHTTP(w, problem(403, "workspace_file_authorization_revoked"))
		return
	}
	data := workspaceFileData{BindingGeneration: b.Generation, Input: input, Root: b.LocalRoot, AuthorizationEpoch: epoch}
	raw, _ := json.Marshal(data)
	p, _ := s.fileHost()
	row, err := p.Queries.SeeyonWorkspaceFileCreate(r.Context(), db.SeeyonWorkspaceFileCreateParams{ID: input.RequestID, OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, AgentID: input.AgentID, RuntimeID: b.RuntimeID, DaemonID: b.DaemonID, Data: raw})
	if err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	var stored workspaceFileData
	if json.Unmarshal(row.Data, &stored) != nil || row.OwnerID != a.UserID || row.WorkspaceID != a.WorkspaceID || row.AgentID != input.AgentID || row.RuntimeID != b.RuntimeID || row.DaemonID != b.DaemonID || stored.BindingGeneration != b.Generation || stored.Input != input || stored.Root != data.Root || stored.AuthorizationEpoch != epoch {
		failHTTP(w, problem(409, "workspace_file_request_conflict"))
		return
	}
	if s.WakeWorkspaceFiles != nil {
		s.WakeWorkspaceFiles(b.RuntimeID)
	}
	respond(w, 202, workspaceFileResponse(row, stored))
}

func workspaceFileResponse(row db.SeeyonWorkspaceFileOperation, data workspaceFileData) WorkspaceFileOperation {
	status := row.Status
	code := data.ErrorCode
	if (status == "pending" || status == "running") && time.Now().After(row.ExpiresAt.Time) {
		status = "expired"
		code = "workspace_file_result_unconfirmed"
	}
	return WorkspaceFileOperation{ImportSummary: data.ImportSummary, MemorySync: data.MemorySync, ID: row.ID, AgentID: row.AgentID, RuntimeID: row.RuntimeID, Path: data.Input.Path, Action: data.Input.Action, Status: status, ErrorCode: code, Result: data.Result}
}

func (s *Service) getWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	a, ok := s.actor(w, r, true)
	if !ok {
		return
	}
	p, err := s.fileHost()
	if err != nil {
		failHTTP(w, err)
		return
	}
	opID := chi.URLParam(r, "fileOperationID")
	if validID(opID) {
		opID = canonicalMemoryID(opID)
	}
	row, err := p.Queries.SeeyonWorkspaceFileGet(r.Context(), opID)
	if err != nil {
		failHTTP(w, translateStoreError(err))
		return
	}
	if row.OwnerID != a.UserID || row.WorkspaceID != a.WorkspaceID {
		failHTTP(w, problem(404, "not_found"))
		return
	}
	var data workspaceFileData
	if json.Unmarshal(row.Data, &data) != nil {
		failHTTP(w, problem(500, "workspace_file_result_invalid"))
		return
	}
	if _, err = s.validateFileOperation(r.Context(), row, data, false); err != nil {
		failHTTP(w, err)
		return
	}
	respond(w, 200, workspaceFileResponse(row, data))
}

func (s *Service) validateFileOperation(ctx context.Context, row db.SeeyonWorkspaceFileOperation, data workspaceFileData, online bool) (*Binding, error) {
	b, rt, err := s.fileTarget(ctx, Actor{UserID: row.OwnerID, WorkspaceID: row.WorkspaceID, Human: true}, row.AgentID, online)
	if err != nil {
		return nil, err
	}
	if b.Generation != data.BindingGeneration || b.LocalRoot != data.Root || b.RuntimeID != row.RuntimeID || b.DaemonID != row.DaemonID || !workspaceFileSupported(rt) {
		return nil, problem(409, "workspace_binding_changed")
	}
	if data.Input.Action == "import_memory" && !workspaceMemoryImportSupported(rt) {
		return nil, problem(409, "runtime_upgrade_required")
	}
	if data.Input.Action == "memory_sync" {
		if incompatibility := memorySyncCompatibility(rt, b); incompatibility != "" {
			return nil, problem(409, incompatibility)
		}
	}
	epoch, err := s.fileEpoch(ctx, row.OwnerID)
	if err != nil || epoch != data.AuthorizationEpoch {
		return nil, problem(403, "workspace_file_authorization_revoked")
	}
	return b, nil
}

// WorkspaceFileCommandScope is used by the daemon adapter before accessing data.
func (s *Service) WorkspaceFileCommandScope(ctx context.Context, id string) (runtimeID, daemonID, ownerID, capability string, err error) {
	p, err := s.fileHost()
	if err != nil {
		return "", "", "", "", err
	}
	row, err := p.Queries.SeeyonWorkspaceFileGet(ctx, id)
	if err != nil {
		return "", "", "", "", translateStoreError(err)
	}
	var data workspaceFileData
	if json.Unmarshal(row.Data, &data) != nil {
		return "", "", "", "", problem(500, "workspace_file_result_invalid")
	}
	capability = protocol.SeeyonWorkspaceFilesCapability
	if data.Input.Action == "memory_sync" {
		capability = protocol.SeeyonMemorySyncCapability
		if data.MemoryBundle != nil {
			capability = portableSyncCapability(len(data.MemoryBundle.Entries))
		}
	} else if data.Input.Action == "import_memory" {
		capability = protocol.SeeyonWorkspaceMemoryImportCapability
	}
	return row.RuntimeID, row.DaemonID, row.OwnerID, capability, nil
}

func (s *Service) ClaimWorkspaceFile(ctx context.Context, id string) (protocol.WorkspaceFileCommand, error) {
	p, err := s.fileHost()
	if err != nil {
		return protocol.WorkspaceFileCommand{}, err
	}
	row, err := p.Queries.SeeyonWorkspaceFileGet(ctx, id)
	if err != nil {
		return protocol.WorkspaceFileCommand{}, translateStoreError(err)
	}
	var data workspaceFileData
	if json.Unmarshal(row.Data, &data) != nil {
		return protocol.WorkspaceFileCommand{}, problem(500, "workspace_file_result_invalid")
	}
	if _, err = s.validateFileOperation(ctx, row, data, true); err != nil {
		return protocol.WorkspaceFileCommand{}, err
	}
	if data.Input.Path == "AGENTS.md" {
		// Serialize reads with writes for this agent. Creation order alone cannot
		// establish which file a delayed request actually observed.
		tx, e := p.Store.Pool.Begin(ctx)
		if e != nil {
			return protocol.WorkspaceFileCommand{}, e
		}
		defer tx.Rollback(ctx)
		q := db.New(tx)
		if _, e = q.SeeyonLockAgentForWorkspaceLink(ctx, db.SeeyonLockAgentForWorkspaceLinkParams{AgentID: row.AgentID, OwnerID: row.OwnerID, WorkspaceID: row.WorkspaceID}); e != nil {
			return protocol.WorkspaceFileCommand{}, translateStoreError(e)
		}
		if e = validateLockedWorkspaceTarget(ctx, q, row, data); e != nil {
			return protocol.WorkspaceFileCommand{}, e
		}
		busy, e := q.SeeyonActiveWorkspaceGuidanceIO(ctx, db.SeeyonActiveWorkspaceGuidanceIOParams{RuntimeID: row.RuntimeID, AgentID: row.AgentID})
		if e != nil {
			return protocol.WorkspaceFileCommand{}, e
		}
		if busy {
			return protocol.WorkspaceFileCommand{}, problem(409, "workspace_file_busy")
		}
		row, err = q.SeeyonWorkspaceFileClaim(ctx, db.SeeyonWorkspaceFileClaimParams{ID: id, ClaimToken: NewID()})
		if err == nil {
			err = tx.Commit(ctx)
		}
	} else {
		row, err = p.Queries.SeeyonWorkspaceFileClaim(ctx, db.SeeyonWorkspaceFileClaimParams{ID: id, ClaimToken: NewID()})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return protocol.WorkspaceFileCommand{}, problem(409, "workspace_file_already_claimed")
	}
	if err != nil {
		return protocol.WorkspaceFileCommand{}, err
	}
	return protocol.WorkspaceFileCommand{MemoryBundle: data.MemoryBundle, MemoryChecksum: data.MemoryChecksum, ID: id, AgentID: row.AgentID, WorkspaceID: row.WorkspaceID, RuntimeID: row.RuntimeID, Root: data.Root, Path: data.Input.Path, Action: data.Input.Action, Content: data.Input.Content, ExpectedChecksum: data.Input.ExpectedChecksum, ClaimToken: row.ClaimToken, ExpiresAt: row.ExpiresAt.Time.UnixMilli()}, nil
}

func (s *Service) PermitWorkspaceFile(ctx context.Context, id, token string) error {
	p, err := s.fileHost()
	if err != nil {
		return err
	}
	row, err := p.Queries.SeeyonWorkspaceFileGet(ctx, id)
	if err != nil {
		return translateStoreError(err)
	}
	if row.Status != "running" || row.ClaimToken != token || token == "" || time.Now().After(row.ExpiresAt.Time) {
		return problem(409, "workspace_file_lease_expired")
	}
	var data workspaceFileData
	if json.Unmarshal(row.Data, &data) != nil {
		return problem(500, "workspace_file_result_invalid")
	}
	_, err = s.validateFileOperation(ctx, row, data, true)
	return err
}

func (s *Service) ReportWorkspaceFile(ctx context.Context, id string, report protocol.WorkspaceFileReport) error {
	p, err := s.fileHost()
	if err != nil {
		return err
	}
	row, err := p.Queries.SeeyonWorkspaceFileGet(ctx, id)
	if err != nil {
		return translateStoreError(err)
	}
	if report.ClaimToken == "" || row.ClaimToken != report.ClaimToken {
		return problem(404, "not_found")
	}
	var data workspaceFileData
	if json.Unmarshal(row.Data, &data) != nil {
		return problem(500, "workspace_file_result_invalid")
	}
	if _, err = s.validateFileOperation(ctx, row, data, false); err != nil {
		return err
	}
	if data.Input.Action == "import_memory" {
		return s.reportWorkspaceImport(ctx, p, row, data, report)
	}
	if report.Import != nil {
		return problem(400, "workspace_file_result_invalid")
	}
	status := "failed"
	if data.Input.Action == "memory_sync" {
		return s.reportMemorySync(ctx, p, row, data, report)
	}
	if report.MemorySync != nil {
		return problem(400, "workspace_file_result_invalid")
	}
	if report.Result != nil {
		result := report.Result
		sum := sha256.Sum256([]byte(result.Content))
		if report.ErrorCode != "" || len(result.Content) > MaxWorkspaceFileBytes || !utf8.ValidString(result.Content) || result.Path != data.Input.Path || result.Scope != "workspace" || hex.EncodeToString(sum[:]) != result.Checksum || (data.Input.Action == "write" && result.Content != data.Input.Content) {
			return problem(400, "workspace_file_result_invalid")
		}
		status = "completed"
	} else if report.ErrorCode == "" || len(report.ErrorCode) > 100 || strings.ContainsAny(report.ErrorCode, " /\\\n\r") {
		return problem(400, "workspace_file_result_invalid")
	}
	if report.Result != nil && sensitiveWorkspaceFile(report.Result.Content) {
		report.Result = nil
		report.ErrorCode = "workspace_file_sensitive"
		status = "failed"
	}
	if row.Status == "completed" || row.Status == "failed" {
		if data.ErrorCode == report.ErrorCode && equalFileResult(data.Result, report.Result) {
			return nil
		}
		return problem(409, "workspace_file_result_changed")
	}
	data.Result = report.Result
	data.ErrorCode = report.ErrorCode
	raw, _ := json.Marshal(data)
	tx, err := p.Store.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if _, err = q.SeeyonLockAgentForWorkspaceLink(ctx, db.SeeyonLockAgentForWorkspaceLinkParams{AgentID: row.AgentID, OwnerID: row.OwnerID, WorkspaceID: row.WorkspaceID}); err != nil {
		return translateStoreError(err)
	}
	if err = validateLockedWorkspaceTarget(ctx, q, row, data); err != nil {
		return err
	}
	n, err := q.SeeyonWorkspaceFileComplete(ctx, db.SeeyonWorkspaceFileCompleteParams{ID: id, ClaimToken: report.ClaimToken, Status: status, Data: raw})
	if err != nil {
		return err
	}
	if n != 1 {
		return problem(409, "workspace_file_result_changed")
	}
	if data.Result != nil || invalidWorkspaceSnapshot(report.ErrorCode) {
		var snapshot []byte
		if data.Result != nil {
			snapshot, _ = json.Marshal(workspaceSnapshot{WorkspaceFileResult: data.Result, HasRules: data.BindingGeneration != "" && workspaceGuidance(data.Result.Content) != ""})
		}
		err = q.SeeyonSaveWorkspaceSnapshot(ctx, db.SeeyonSaveWorkspaceSnapshotParams{AgentID: row.AgentID, OwnerID: row.OwnerID, WorkspaceID: row.WorkspaceID, RuntimeID: row.RuntimeID, DaemonID: row.DaemonID, LocalRoot: data.Root, Generation: data.BindingGeneration, Snapshot: snapshot, SnapshotOrder: row.UpdatedAt})
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func equalFileResult(a, b *protocol.WorkspaceFileResult) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func (s *Service) WorkspaceFilePending(ctx context.Context, runtimeID string) []string {
	p, err := s.fileHost()
	if err != nil {
		return nil
	}
	ids, err := p.Queries.SeeyonWorkspaceFilePending(ctx, runtimeID)
	if err != nil {
		return nil
	}
	return ids
}
