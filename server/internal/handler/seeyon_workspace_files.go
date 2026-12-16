package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (h *Handler) configureSeeyonWorkspaceFiles() {
	h.SeeyonAgents.AuthorizeWorkspaceFiles = func(ctx context.Context, user string) (string, error) {
		if h.LDAP == nil {
			return "", nil
		}
		id, err := util.ParseUUID(user)
		if err != nil {
			return "", err
		}
		binding, err := h.LDAP.Check(ctx, id)
		if err != nil {
			return "", err
		}
		return uuidToString(binding.Epoch), nil
	}
	h.SeeyonAgents.WakeWorkspaceFiles = func(runtime string) { h.requestDaemonPendingWork(runtime, protocol.PendingWorkKindLocalSkills) }
}

func (h *Handler) pendingSeeyonWorkspaceFiles(ctx context.Context, runtime string, ack *protocol.DaemonHeartbeatAckPayload) {
	if h.SeeyonAgents != nil {
		ack.PendingWorkspaceFiles = h.SeeyonAgents.WorkspaceFilePending(ctx, runtime)
	}
}

func fileCommandError(w http.ResponseWriter, err error) {
	var api *plaza.APIError
	if errors.As(err, &api) {
		writeJSON(w, api.Status, map[string]string{"error": api.Code, "code": api.Code})
		return
	}
	writeJSON(w, 500, map[string]string{"error": "workspace_file_unavailable", "code": "workspace_file_unavailable"})
}

func (h *Handler) workspaceFileDaemonScope(w http.ResponseWriter, r *http.Request) (string, bool) {
	// A task control credential may operate its task, not unrelated owner files.
	if _, control := r.Context().Value(ldapControlKey{}).(ldapControlClaims); control || r.Header.Get("X-Actor-Source") == "task_token" {
		writeError(w, 403, "daemon identity required")
		return "", false
	}
	if h.SeeyonAgents == nil {
		writeError(w, 503, "workspace files unavailable")
		return "", false
	}
	id := chi.URLParam(r, "requestId")
	runtime, daemon, owner, capability, err := h.SeeyonAgents.WorkspaceFileCommandScope(r.Context(), id)
	if err != nil {
		fileCommandError(w, err)
		return "", false
	}
	rt, ok := h.requireDaemonRuntimeAccess(w, r, runtime)
	if !ok {
		return "", false
	}
	if rt.DaemonID.String != daemon || uuidToString(rt.OwnerID) != owner || !runtimeHasCapability(rt.Metadata, capability) {
		writeError(w, 404, "request not found")
		return "", false
	}
	if (capability == agentmemory.ExpandedPortableLibraryCapability || capability == agentmemory.LargeMemoryLibraryCapability || capability == protocol.SeeyonMemorySyncCapability || capability == protocol.SeeyonWorkspaceMemoryImportCapability) && !requestHasClientCapability(r, capability) {
		writeJSON(w, 409, map[string]string{"error": "runtime_upgrade_required", "code": "runtime_upgrade_required"})
		return "", false
	}
	return id, true
}

func (h *Handler) ClaimSeeyonWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	id, ok := h.workspaceFileDaemonScope(w, r)
	if !ok {
		return
	}
	command, err := h.SeeyonAgents.ClaimWorkspaceFile(r.Context(), id)
	if err != nil {
		fileCommandError(w, err)
		return
	}
	writeJSON(w, 200, command)
}

func (h *Handler) PermitSeeyonWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	id, ok := h.workspaceFileDaemonScope(w, r)
	if !ok {
		return
	}
	var input struct {
		ClaimToken string `json:"claim_token"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input) != nil {
		writeError(w, 400, "invalid request")
		return
	}
	if err := h.SeeyonAgents.PermitWorkspaceFile(r.Context(), id, input.ClaimToken); err != nil {
		fileCommandError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (h *Handler) ReportSeeyonWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	id, ok := h.workspaceFileDaemonScope(w, r)
	if !ok {
		return
	}
	var report protocol.WorkspaceFileReport
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 6*protocol.MaxWorkspaceMemoryBytes+64*1024)).Decode(&report) != nil {
		writeError(w, 400, "invalid report")
		return
	}
	if err := h.SeeyonAgents.ReportWorkspaceFile(r.Context(), id, report); err != nil {
		fileCommandError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
