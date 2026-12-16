// seeyon: 指派前的个人变量就绪检查。只返回名字，不解密、不写审计。
//
// Why: assignment is the one trigger with no reply the assigner reads. The
// enqueue seam refuses a run when the initiator is missing a referenced
// variable or when a referenced name clashes with the agent's own environment,
// but the write still succeeds. This read-only answer lets the assignment
// confirmation explain the refusal before the write, in the UI's language. A
// squad assignment runs its leader, so the squad route reports the leader's
// readiness through the same computation.
package handler

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type AgentVariableReadinessResponse struct {
	RequiredVariables []string `json:"required_variables"`
	Missing           []string `json:"missing"`
	Conflicts         []string `json:"conflicts"`
	OK                bool     `json:"ok"`
}

// variableReadinessFor is the shared answer for an agent: what the caller has
// not configured, and which references the agent itself also defines as env
// keys. Names only — never values.
func (h *Handler) variableReadinessFor(ctx context.Context, agent db.Agent, userID string) (AgentVariableReadinessResponse, error) {
	userUUID, err := util.ParseUUID(userID)
	if err != nil {
		return AgentVariableReadinessResponse{}, err
	}
	settings, err := h.AgentSecrets.Settings(agent)
	if err != nil {
		return AgentVariableReadinessResponse{}, err
	}
	refs, err := h.Variables.EffectiveRefs(ctx, settings)
	if err != nil {
		return AgentVariableReadinessResponse{}, err
	}
	missing, err := variables.MissingNames(ctx, h.Queries, userUUID, refs)
	if err != nil {
		return AgentVariableReadinessResponse{}, err
	}
	conflicts := variables.ConflictingNames(settings, refs)
	if missing == nil {
		missing = []string{}
	}
	if conflicts == nil {
		conflicts = []string{}
	}
	return AgentVariableReadinessResponse{
		RequiredVariables: refs,
		Missing:           missing,
		Conflicts:         conflicts,
		OK:                len(missing) == 0 && len(conflicts) == 0,
	}, nil
}

// GetAgentVariableReadiness — GET /api/agents/{id}/variable-readiness
func (h *Handler) GetAgentVariableReadiness(w http.ResponseWriter, r *http.Request) {
	if h.Variables == nil {
		writeError(w, http.StatusServiceUnavailable, "personal variables are not configured on this instance")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	// Same visibility rule as GetAgent: shared agents are visible to the
	// receiving workspace; everything else uses the private-agent view gate.
	viewingWorkspaceID := h.resolveWorkspaceID(r)
	agentWorkspaceID := uuidToString(agent.WorkspaceID)
	shared := agentReachedThroughSharing(agent, viewingWorkspaceID)
	if shared && agent.SystemKey.Valid && agent.SystemKey.String != "" && !agent.IsGlobal {
		share, err := h.Queries.GetAgentWorkspaceShare(r.Context(), db.GetAgentWorkspaceShareParams{AgentID: agent.ID, WorkspaceID: parseUUID(viewingWorkspaceID)})
		if err != nil || !share.CreatedBy.Valid || uuidToString(share.CreatedBy) != userID {
			writeError(w, http.StatusForbidden, "you do not have access to this agent")
			return
		}
	}
	if !shared {
		actorType, actorID := h.resolveActor(r, userID, agentWorkspaceID)
		if !h.canAccessPrivateAgent(r.Context(), agent, actorType, actorID, agentWorkspaceID) {
			writeError(w, http.StatusForbidden, "you do not have access to this agent")
			return
		}
	}
	out, err := h.variableReadinessFor(r.Context(), agent, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load personal variables")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// GetSquadVariableReadiness — GET /api/squads/{id}/variable-readiness
//
// A squad assignment runs its leader; report the leader's readiness so the
// confirmation can warn about the same variables the enqueue seam checks.
func (h *Handler) GetSquadVariableReadiness(w http.ResponseWriter, r *http.Request) {
	if h.Variables == nil {
		writeError(w, http.StatusServiceUnavailable, "personal variables are not configured on this instance")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	squadID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "squad id")
	if !ok {
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace id")
	if !ok {
		return
	}
	squad, err := h.Queries.GetSquadInWorkspace(r.Context(), db.GetSquadInWorkspaceParams{
		ID:          squadID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "squad not found")
		return
	}
	leader, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{ID: squad.LeaderID, WorkspaceID: workspaceID})
	if err != nil || leader.ArchivedAt.Valid {
		writeError(w, http.StatusBadRequest, "squad leader is unavailable")
		return
	}
	out, err := h.variableReadinessFor(r.Context(), leader, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load personal variables")
		return
	}
	writeJSON(w, http.StatusOK, out)
}
