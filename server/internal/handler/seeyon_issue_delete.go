package handler

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// prepareIssueDeletionEffects keeps native task/autopilot settlement in the
// transaction whose workflow guards authorize the whole deletion batch.
func (h *Handler) prepareIssueDeletionEffects(ctx context.Context, q *db.Queries, issues []db.Issue) ([]db.AgentTaskQueue, error) {
	if err := workflows.LockIssueDeletionEffects(ctx, q, issues); err != nil {
		return nil, err
	}
	cancelled := []db.AgentTaskQueue{}
	for _, issue := range issues {
		rows, err := q.CancelAgentTasksByIssue(ctx, issue.ID)
		if err != nil {
			return nil, err
		}
		cancelled = append(cancelled, rows...)
		if _, err := q.FailAutopilotRunsByIssue(ctx, issue.ID); err != nil {
			return nil, err
		}
	}
	if err := service.SettleTerminalTaskState(ctx, q, cancelled...); err != nil {
		return nil, err
	}
	return cancelled, nil
}

func (h *Handler) publishIssueDeletionCancellations(ctx context.Context, issues []db.Issue, cancelled []db.AgentTaskQueue) {
	workspaceByIssue := map[pgtype.UUID]pgtype.UUID{}
	for _, issue := range issues {
		workspaceByIssue[issue.ID] = issue.WorkspaceID
	}
	groups := map[pgtype.UUID][]db.AgentTaskQueue{}
	for _, task := range cancelled {
		ws := workspaceByIssue[task.IssueID]
		groups[ws] = append(groups[ws], task)
	}
	for ws, tasks := range groups {
		h.TaskService.BroadcastCancelledTasks(ctx, uuidToString(ws), tasks)
	}
}
