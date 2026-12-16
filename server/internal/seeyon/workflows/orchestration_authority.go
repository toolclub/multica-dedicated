package workflows

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A live task with this workflow's context may collaborate on its plan and
// execution. Authentication, invocation rights and LDAP eligibility remain
// authoritative; the workflow adds no coordinator or assignee role list.
func taskMayCoordinateExecution(ctx context.Context, q *db.Queries, taskID pgtype.UUID, d db.SeeyonWorkflowDocument) bool {
	task, err := q.GetAgentTask(ctx, taskID)
	if err != nil || !task.AgentID.Valid || (task.Status != "dispatched" && task.Status != "running") {
		return false
	}
	return workflowTaskParticipant(ctx, q, task, d)
}

// Participation determines intended capabilities while preparing a task's
// context; write admission additionally requires an active execution above.
func taskMayParticipate(ctx context.Context, q *db.Queries, taskID pgtype.UUID, d db.SeeyonWorkflowDocument) bool {
	task, err := q.GetAgentTask(ctx, taskID)
	return err == nil && workflowTaskParticipant(ctx, q, task, d)
}

func workflowTaskParticipant(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, d db.SeeyonWorkflowDocument) bool {
	if !task.AgentID.Valid || !taskMayUse(ctx, q, task.ID, d) {
		return false
	}
	if d.ChatSessionID.Valid && !d.IssueID.Valid {
		chat, err := q.GetChatSession(ctx, d.ChatSessionID)
		if err != nil || chat.WorkspaceID != d.WorkspaceID {
			return false
		}
		originator := task.OriginatorUserID
		if !originator.Valid {
			originator = task.InitiatorUserID
		}
		return originator.Valid && originator == chat.CreatorID
	}
	return true
}
