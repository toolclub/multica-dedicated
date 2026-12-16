package workflows

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// LockReviewNotification runs after the native parent Issue lock and before
// writing either a member inbox item or an agent wakeup in that transaction.
func LockReviewNotification(ctx context.Context, q *db.Queries, op WorkflowOperation) (Coordinator, string, error) {
	d, err := q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: op.WorkspaceID, ID: op.DocumentID})
	if err != nil {
		return Coordinator{}, "", err
	}
	if d.DeletedAt.Valid || d.IssueID != op.ParentIssueID || !d.IssueID.Valid {
		return Coordinator{}, "", Fail(409, "workflow_binding_changed")
	}
	if _, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID}); err != nil {
		return Coordinator{}, "", err
	}
	n, err := q.SeeyonLockWorkflowNodeForDescendantIssue(ctx, db.SeeyonLockWorkflowNodeForDescendantIssueParams{WorkspaceID: op.WorkspaceID, ID: op.IssueID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Coordinator{}, "", Fail(409, "workflow_binding_changed")
	}
	if err != nil {
		return Coordinator{}, "", err
	}
	if n.DocumentID != op.DocumentID || n.NodeID != op.NodeID || n.Round != op.Round || n.IssueID != op.IssueID {
		return Coordinator{}, "", Fail(409, "workflow_stale_round")
	}
	if op.DispatchEpoch < 1 || n.DispatchEpoch != op.DispatchEpoch {
		return Coordinator{}, "", Fail(409, "workflow_stale_dispatch")
	}
	if n.State != NodeReview {
		return Coordinator{}, "", Fail(409, "workflow_transition_invalid")
	}
	target, err := ResolveCoordinator(ctx, q, d)
	if err != nil {
		return Coordinator{}, "", err
	}
	child, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: op.WorkspaceID, ID: op.IssueID})
	if err != nil {
		return Coordinator{}, "", err
	}
	category, err := issuestatus.CategoryWithError(ctx, q, op.WorkspaceID, child.Status)
	if err != nil {
		return Coordinator{}, "", err
	}
	state := "in_review"
	if category == issuestatus.CategoryDone {
		state = "done"
	}
	return target, state, nil
}

func GuardReviewWakeup(ctx context.Context, q *db.Queries, parent db.Issue, agent string, condition json.RawMessage) (json.RawMessage, error) {
	cap, ok := ctx.Value(managedOperationKey{}).(managedOperation)
	if !ok || cap.kind != OperationReviewNotify {
		return condition, nil
	}
	if cap.parent != parent.ID {
		return nil, Fail(409, "workflow_binding_changed")
	}
	op := WorkflowOperation{WorkspaceID: parent.WorkspaceID, DocumentID: cap.document, ParentIssueID: cap.parent, IssueID: cap.issue, NodeID: cap.node, Round: cap.round, DispatchEpoch: cap.epoch}
	coordinator, state, err := LockReviewNotification(ctx, q, op)
	if err != nil {
		return nil, err
	}
	if coordinator.Type != "agent" || coordinator.ID != uid(agent) {
		return nil, Fail(409, "workflow_binding_changed")
	}
	return json.Marshal(map[string]any{"type": "other_issue", "issue_id": str(cap.issue), "state": state})
}
