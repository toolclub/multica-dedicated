// Handlers for cross-workspace agent sharing (spec: simplified sharing).
//
// A share is one row: "this agent is available in that workspace". There is no
// copy — the agent keeps its single definition and its own runtime — so the
// receiving workspace is read-only by construction. Either side's owner/admin
// can delete the row (bidirectional revocation). by AI.Coding

package handler

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// AgentShareResponse is one share row.
type AgentShareResponse struct {
	AgentID     string `json:"agent_id"`
	WorkspaceID string `json:"workspace_id"`
	CreatedAt   string `json:"created_at"`
}

// CreateAgentShareRequest is the body of POST /api/agents/{id}/shares.
type CreateAgentShareRequest struct {
	WorkspaceID string `json:"workspace_id"`
}

// ListAgentShares — GET /api/agents/{id}/shares (publisher side).
func (h *Handler) ListAgentShares(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !h.canManageAgent(w, r, agent) {
		return
	}
	rows, err := h.Queries.ListAgentWorkspaceSharesByAgent(r.Context(), agent.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list shares")
		return
	}
	out := make([]AgentShareResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, AgentShareResponse{
			AgentID:     uuidToString(row.AgentID),
			WorkspaceID: uuidToString(row.WorkspaceID),
			CreatedAt:   timestampToString(row.CreatedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

// CreateAgentShare — POST /api/agents/{id}/shares.
// Validation (spec S-13): not the agent's own workspace, target must exist.
func (h *Handler) CreateAgentShare(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !h.canManageAgent(w, r, agent) {
		return
	}
	var req CreateAgentShareRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, req.WorkspaceID, "workspace_id")
	if !ok {
		return
	}
	if wsID == agent.WorkspaceID {
		writeError(w, http.StatusBadRequest, "agent already belongs to this workspace")
		return
	}
	// The target workspace must exist; the origin workspace's owner/admin
	// cannot share into a workspace that is not there.
	targetWorkspace, err := h.Queries.GetWorkspace(r.Context(), wsID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "workspace not found")
		return
	}
	// And the sharer must belong to the workspace they are sharing into: you
	// cannot publish an agent into a workspace you have no standing in
	// (spec S-13). 这一条必须排在策略判断之前：否则任何登录用户对任意工作区
	// 发一次分享，都能凭 409/403 的差别探出对方是否禁止外来智能体。
	if _, err := h.getWorkspaceMember(r.Context(), requestUserID(r), uuidToString(wsID)); err != nil {
		writeError(w, http.StatusForbidden, "you are not a member of the target workspace")
		return
	}
	// seeyon: 目标工作区禁止外来智能体时，分享请求当场被拒并给出原因，而不是
	// 悄悄建一条永远跑不起来的共享（spec FR3 / AC3）。原因回给发布方，因为
	// 是他的请求被拒了。
	if sharing.PolicyDenies(sharing.ParsePolicy(targetWorkspace.Settings)) {
		writeError(w, http.StatusConflict, "the target workspace does not accept shared agents")
		return
	}
	// seeyon: 已归档的智能体跑不起来，分享它只会给对方留一条废记录（spec LC-6）。
	// 放在成员资格与策略之后：能走到这里的人本来就有权管理该智能体，不构成探测。
	if agent.ArchivedAt.Valid {
		writeError(w, http.StatusConflict, "this agent is archived and cannot be shared")
		return
	}
	// A sharer may bring at most one built-in agent of each kind into a
	// receiving workspace: the receiver already has its own Mika (every
	// workspace gets one), so a second shared Mika from the same sharer would
	// just be a duplicate no one else may chat with anyway. Re-sharing the
	// same agent stays idempotent (the count excludes it via the ON CONFLICT
	// upsert semantics: the existing row IS this agent's).
	if agent.SystemKey.Valid && agent.SystemKey.String != "" {
		dup, err := h.Queries.CountSharedBuiltinAgentsBySharer(r.Context(),
			db.CountSharedBuiltinAgentsBySharerParams{
				WorkspaceID: wsID,
				CreatedBy:   parseUUID(requestUserID(r)),
				SystemKey:   agent.SystemKey,
			})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to check existing shares")
			return
		}
		alreadyShared := false
		if existing, err := h.Queries.GetAgentWorkspaceShare(r.Context(), db.GetAgentWorkspaceShareParams{
			AgentID: agent.ID, WorkspaceID: wsID,
		}); err == nil {
			alreadyShared = uuidToString(existing.AgentID) == uuidToString(agent.ID)
		}
		if dup > 0 && !alreadyShared {
			writeError(w, http.StatusConflict,
				"you have already shared a "+agent.SystemKey.String+" agent with this workspace")
			return
		}
	}

	actor := parseUUID(requestUserID(r))
	share, err := h.Queries.CreateAgentWorkspaceShare(r.Context(), db.CreateAgentWorkspaceShareParams{
		AgentID:     agent.ID,
		WorkspaceID: wsID,
		CreatedBy:   actor,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to share agent")
		return
	}
	// seeyon: 通知接收方 owner/admin 有一条共享在本区生效（spec FR10/AC2）。
	// 分享人取记录里的 created_by：幂等再分享不会改写它，用"当前操作者"会把
	// 代分享的 admin 误报成分享人（对内建共享而言这个身份是有语义的）。
	sharing.NewNotifier(h.Queries, h.PublishInboxItem).ShareActivated(r.Context(), agent, wsID, share.CreatedBy, actor)
	writeJSON(w, http.StatusCreated, AgentShareResponse{
		AgentID:     uuidToString(agent.ID),
		WorkspaceID: uuidToString(wsID),
		// 幂等再分享返回的是**已有记录**的创建时间，而不是"现在"。
		CreatedAt: timestampToString(share.CreatedAt),
	})
}

// DeleteAgentShare — DELETE /api/agents/{id}/shares/{workspaceID}.
//
// Revocation is bidirectional (spec R2): the publisher (agent owner, or the
// publishing workspace's owner/admin) and the receiving workspace's
// owner/admin can both drop the row. Idempotent — deleting a share that is
// already gone still succeeds.
func (h *Handler) DeleteAgentShare(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "workspaceID"), "workspace_id")
	if !ok {
		return
	}
	// seeyon: 双向撤销的准入判定在 fork 文件里（含"这次是不是接收方在移除"）。
	allowed, receiverSide := h.canRevokeAgentShare(r, agent, uuidToString(wsID))
	if !allowed {
		writeError(w, http.StatusForbidden, "only the agent owner, the publishing workspace's admins, or the receiving workspace's admins can revoke this share")
		return
	}
	// seeyon: 接收方移除时要通知发布方（spec FR10）；发布方自己撤销不必通知自己。
	shareRow, shareErr := h.Queries.GetAgentWorkspaceShare(r.Context(), db.GetAgentWorkspaceShareParams{
		AgentID:     agent.ID,
		WorkspaceID: wsID,
	})
	if _, err := h.Queries.DeleteAgentWorkspaceShare(r.Context(), db.DeleteAgentWorkspaceShareParams{
		AgentID:     agent.ID,
		WorkspaceID: wsID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke share")
		return
	}
	if receiverSide && shareErr == nil {
		sharing.NewNotifier(h.Queries, h.PublishInboxItem).ShareRemoved(
			r.Context(), agent, wsID, shareRow.CreatedBy, parseUUID(requestUserID(r)))
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

// RemoveWorkspaceShare — DELETE /api/workspaces/{workspaceID}/shares/{agentID}
// (receiving workspace removes it; spec R2 bidirectional revocation).
func (h *Handler) RemoveWorkspaceShare(w http.ResponseWriter, r *http.Request) {
	// seeyon: 以路径里的 {workspaceID} 为准。此前只从 header/上下文解析，路径参数形同装饰，
	// 跨工作区调用时会把"移除别区的共享"判到调用方自己的工作区上（spec FR8 的移除动作）。
	wsID := chi.URLParam(r, "workspaceID")
	if wsID == "" {
		wsID = h.resolveWorkspaceID(r)
	}
	if wsID == "" {
		writeError(w, http.StatusBadRequest, "workspace id required")
		return
	}
	if _, ok := h.requireWorkspaceRole(w, r, wsID, "workspace not found", "owner", "admin"); !ok {
		return
	}
	agentID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "agentID"), "agent_id")
	if !ok {
		return
	}
	// seeyon: 移除前读一次共享记录——失效通知要发给分享人（spec FR10）。
	shareRow, shareErr := h.Queries.GetAgentWorkspaceShare(r.Context(), db.GetAgentWorkspaceShareParams{
		AgentID:     agentID,
		WorkspaceID: parseUUID(wsID),
	})
	if _, err := h.Queries.DeleteAgentWorkspaceShare(r.Context(), db.DeleteAgentWorkspaceShareParams{
		AgentID:     agentID,
		WorkspaceID: parseUUID(wsID),
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to remove share")
		return
	}
	if shareErr == nil {
		if agent, aerr := h.Queries.GetAgent(r.Context(), agentID); aerr == nil {
			sharing.NewNotifier(h.Queries, h.PublishInboxItem).ShareRemoved(
				r.Context(), agent, parseUUID(wsID), shareRow.CreatedBy, parseUUID(requestUserID(r)))
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

// requiredVariableNames returns the variable names an agent references,
// exposed to viewers so a receiving workspace knows what to configure even
// when the reference only lives in the hidden MCP config (spec S-16).
func (h *Handler) requiredVariableNames(agent db.Agent) []string {
	settings, err := h.AgentSecrets.Settings(agent)
	if err != nil {
		return variables.InstructionRefs(agent)
	}
	refs := variables.CollectRefs(settings)
	if refs == nil {
		return []string{}
	}
	return refs
}
