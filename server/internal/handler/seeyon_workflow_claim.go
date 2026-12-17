package handler

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// hydrateWorkflowReference uses existing per-turn text fields so older daemons
// receive the pinned reference without changing the runtime protocol or brief.
func (h *Handler) hydrateWorkflowReference(ctx context.Context, task db.AgentTaskQueue, response *AgentTaskResponse) error {
	return h.hydrateWorkflowReferenceWithRequest(ctx, nil, task, response)
}

// hydrateWorkflowReferenceWithRequest negotiates compact v2 workflow delivery
// for daemons advertising seeyon-workflow-context-v2 and preserves legacy inline
// injection for older daemons.
func (h *Handler) hydrateWorkflowReferenceWithRequest(ctx context.Context, r *http.Request, task db.AgentTaskQueue, response *AgentTaskResponse) error {
	// Only a Mika chat can carry an editor session. Keep the input used by
	// retries and memory extraction intact and avoid instance/start prompts.
	if response.LookupWorkflowProposal && response.Agent != nil {
		editor, err := workflows.TemplatePanelInstructions(ctx, h.Queries, task)
		if err != nil {
			return err
		}
		if editor != "" {
			response.LookupWorkflowProposal = false
			response.Agent.ChatWorkViaIssue = false
			if response.Agent.SystemInstructions != "" {
				response.Agent.SystemInstructions += "\n\n" + editor
			} else {
				response.Agent.Instructions += "\n\n" + editor
			}
			return nil
		}
	}
	ctx = workflows.WithAgentSecrets(ctx, h.AgentSecrets)
	if r != nil && requestHasClientCapability(r, protocol.SeeyonWorkflowContextV2) {
		payload, err := workflows.TaskContextV2(ctx, h.Queries, task)
		if err != nil || payload == nil {
			return err
		}
		h.attachWorkflowCompletionCheck(ctx, task, response)
		response.SeeyonWorkflow = payload
		return nil
	}
	text, err := workflows.TaskContext(ctx, h.Queries, task)
	if err != nil || text == "" {
		return err
	}
	h.attachWorkflowCompletionCheck(ctx, task, response)
	switch {
	case task.ChatSessionID.Valid:
		response.ChatMessage += "\n\n" + text
	case response.QuickCreatePrompt != "":
		response.QuickCreatePrompt += "\n\n" + text
	case task.TriggerCommentID.Valid && response.WakeupID == "":
		response.TriggerCommentContent += "\n\n" + text
	default:
		response.HandoffNote += "\n\n" + text
	}
	return nil
}

func (h *Handler) attachWorkflowCompletionCheck(ctx context.Context, task db.AgentTaskQueue, response *AgentTaskResponse) {
	// Optional verification must not prevent an otherwise valid task claim.
	if reference, checkErr := workflows.CompletionCheckReference(ctx, h.Queries, task, task.TriggerCommentID.Valid && response.TriggerAuthorType == "member" && response.WakeupID == ""); checkErr != nil {
		slog.Warn("workflow completion check unavailable", "task_id", task.ID, "error", checkErr)
	} else {
		response.WorkflowCompletionCheck = reference
	}
}
