package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type suppressedWakeup struct{ code string }

func (e *suppressedWakeup) Error() string { return e.code }

// CreateManagedWakeupTask binds native wakeups before they become claimable.
// A wakeup may continue the current assigned work, never start another round.
func CreateManagedWakeupTask(ctx context.Context, q *db.Queries, p db.CreateWakeupTaskParams) (db.AgentTaskQueue, error) {
	input := db.CreateAgentTaskParams{AgentID: p.AgentID, RuntimeID: p.RuntimeID, IssueID: p.IssueID, SquadID: p.SquadID, TriggerCommentID: p.TriggerCommentID, DelegatedFromTaskID: p.DelegatedFromTaskID, RerunOfTaskID: p.RerunOfTaskID}
	task, err := createManagedAgentTask(ctx, q, input, managedTaskWakeup, func() (db.AgentTaskQueue, error) { return q.CreateWakeupTask(ctx, p) })
	var failure *Failure
	if errors.As(err, &failure) {
		switch failure.ErrorCode {
		case "workflow_assignee_mismatch", "workflow_transition_requires_coordination", "workflow_execution_not_active", "workflow_stale_round", "workflow_stale_dispatch":
			return task, &suppressedWakeup{code: failure.ErrorCode}
		}
	}
	return task, err
}

// FinishSuppressedWakeup consumes only this firing using the native schedule's
// next state. It never permanently disables a rule needed by a later work round.
func FinishSuppressedWakeup(ctx context.Context, q *db.Queries, cause error, rule pgtype.UUID, receipts []pgtype.UUID, enabled bool, next pgtype.Timestamptz) (bool, error) {
	var suppressed *suppressedWakeup
	if !errors.As(cause, &suppressed) {
		return false, nil
	}
	if err := q.ConsumeWakeupReceipts(ctx, db.ConsumeWakeupReceiptsParams{Ids: receipts}); err != nil {
		return true, err
	}
	err := q.AdvanceIssueWakeup(ctx, db.AdvanceIssueWakeupParams{ID: rule, Enabled: enabled, NextFireAt: next, LastError: pgtype.Text{String: "Wakeup skipped: " + FailureMessage(suppressed.code), Valid: true}})
	return true, err
}
