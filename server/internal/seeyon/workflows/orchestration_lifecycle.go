package workflows

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// DeleteExecutionWorkspace participates in the ordinary workspace teardown.
func DeleteExecutionWorkspace(ctx context.Context, q *db.Queries, ws pgtype.UUID) error {
	// Reconcile locks the execution before its nodes and operations. Acquire all
	// execution locks in a stable order before deleting any of their children.
	if _, err := q.SeeyonLockWorkflowWorkspaceExecutions(ctx, ws); err != nil {
		return err
	}
	for _, remove := range []func(context.Context, pgtype.UUID) error{q.SeeyonDeleteWorkspacePanelChats, q.SeeyonDeleteWorkflowExecutionRuns, q.SeeyonDeleteWorkflowExecutionOperations, q.SeeyonDeleteWorkflowExecutionNodes, q.SeeyonDeleteWorkflowExecutions} {
		if e := remove(ctx, ws); e != nil {
			return e
		}
	}
	return nil
}

// ParentIssueDeleted runs under the deletion transaction's document locks.
func ParentIssueDeleted(ctx context.Context, q *db.Queries, ws, issue pgtype.UUID) error {
	executions, err := q.SeeyonLockWorkflowExecutionsForParentIssue(ctx, db.SeeyonLockWorkflowExecutionsForParentIssueParams{WorkspaceID: ws, IssueID: issue})
	if err != nil {
		return err
	}
	for _, execution := range executions {
		next, err := NextExecution(execution, ExecutionEvent{Kind: ExecutionParentDeleted})
		if err != nil {
			return err
		}
		if next.State != execution.State || next.Reason != execution.Reason {
			if _, err = q.SeeyonSetWorkflowExecutionState(ctx, db.SeeyonSetWorkflowExecutionStateParams{WorkspaceID: ws, DocumentID: execution.DocumentID, State: next.State, Reason: next.Reason}); err != nil {
				return err
			}
			if err = q.SeeyonBumpWorkflowGeneration(ctx, db.SeeyonBumpWorkflowGenerationParams{WorkspaceID: ws, DocumentID: execution.DocumentID}); err != nil {
				return err
			}
		}
	}
	return q.SeeyonDetachWorkflowParentIssue(ctx, db.SeeyonDetachWorkflowParentIssueParams{WorkspaceID: ws, IssueID: issue})
}
