package handler

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// hydrateWorkflowMessages keeps immutable reference attachments on historical messages.
func (h *Handler) hydrateWorkflowMessages(ctx context.Context, messages []db.ChatMessage, out []ChatMessageResponse) error {
	ids := []pgtype.UUID{}
	for _, m := range messages {
		if m.Role == "user" && m.TaskID.Valid {
			ids = append(ids, m.TaskID)
		}
	}
	refs, e := workflows.SnapshotRefs(ctx, h.Queries, ids)
	if e != nil {
		return e
	}
	for i, m := range messages {
		if m.Role != "user" {
			continue
		}
		if ref, ok := refs[uuidToString(m.TaskID)]; ok {
			out[i].WorkflowReferenceID = uuidToString(ref.DocumentID)
			out[i].WorkflowRevision = ref.Revision
			out[i].WorkflowRequirementStart = workflows.RequirementStartForMessage(ref)
		}
	}
	return nil
}

func withWorkflowRequirementStart(w http.ResponseWriter, r *http.Request, req SendChatMessageRequest, agent db.Agent, actorType string) (*http.Request, bool) {
	if req.WorkflowRequirementStart == nil {
		return r, true
	}
	isHumanMika := actorType == "member" && agent.SystemKey.String == "mika" &&
		req.WorkflowConfirmPlanHash == "" && r.Header.Get("X-Actor-Source") != "task_token"
	ctx, err := workflows.WithRequirementStart(r.Context(), *req.WorkflowRequirementStart, req.WorkflowReferenceID, isHumanMika)
	if err != nil {
		workflows.WriteError(w, err)
		return r, false
	}
	return r.WithContext(ctx), true
}
