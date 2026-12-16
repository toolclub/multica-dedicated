package handler

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) prepareSeeyonIssueCreate(w http.ResponseWriter, r *http.Request, ws, parent pgtype.UUID, kind *pgtype.Text, id *pgtype.UUID, req *CreateIssueRequest) bool {
	actorType, actorID := h.resolveActor(r, requestUserID(r), uuidToString(ws))
	if actorType != "agent" || r.Header.Get("X-Task-ID") == "" {
		return true
	}
	task, ok := h.taskFromRequestHeader(r)
	if !ok || uuidToString(task.AgentID) != actorID {
		workflows.WriteError(w, workflows.Fail(403, "workflow_task_scope_mismatch"))
		return false
	}
	if req.Standalone {
		if task.IssueID.Valid || !task.ChatSessionID.Valid {
			writeError(w, http.StatusBadRequest, "--standalone creates a separate ordinary task from a chat; use workflow execution for a planned node")
			return false
		}
		if req.ProjectID == nil {
			session, err := h.Queries.GetChatSessionInWorkspace(r.Context(), db.GetChatSessionInWorkspaceParams{ID: task.ChatSessionID, WorkspaceID: ws})
			if err != nil {
				workflows.WriteError(w, err)
				return false
			}
			if session.ProjectID.Valid {
				projectID := uuidToString(session.ProjectID)
				req.ProjectID = &projectID
			}
		}
		return true
	}
	nextKind, nextID, err := workflows.ParentCoordinator(r.Context(), h.Queries, ws, parent, task.ID, task.AgentID, *kind, *id)
	if err != nil {
		workflows.WriteError(w, err)
		return false
	}
	*kind, *id = nextKind, nextID
	return true
}
