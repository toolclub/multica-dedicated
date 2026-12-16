package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	manualCompletionReason = "workflow_manually_completed"
	manualBlockReason      = "workflow_issue_blocked"
	manualReopenReason     = "workflow_status_reopened"
)

func manuallyCompleted(n db.SeeyonWorkflowNode) bool {
	return n.State == NodeAccepted && n.Reason == manualCompletionReason
}

// The normal Issue write already locks the Issue. Acquire the execution before
// its node when reopening might also reactivate a completed execution.
func lockExecutionForStatusReopen(ctx context.Context, q *db.Queries, issue db.Issue, p db.UpdateIssueParams) error {
	if _, internal := ctx.Value(managedOperationKey{}).(managedOperation); internal || !p.Status.Valid || (p.Status.String == issue.Status && statusIntent(ctx).Mode != statusAdvance) {
		return nil
	}
	n, err := q.SeeyonWorkflowNodeForIssue(ctx, db.SeeyonWorkflowNodeForIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if n.AcceptedIssueRevision == 0 && !n.AcceptedRunID.Valid && issuestatus.Effective(ctx, q, issue.WorkspaceID, issue.Status) != issuestatus.Done {
		return nil
	}
	_, err = q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID})
	return err
}

func recordExplicitNodeStatus(ctx context.Context, q *db.Queries, issue db.Issue, managed db.SeeyonWorkflowNodeForIssueRow, n db.SeeyonWorkflowNode, category string) error {
	n.StatusDisposition = ""
	if category == issuestatus.CategoryDone {
		if n.State == NodeAccepted {
			return nil
		}
		// Invalidate queued operations and reports without discarding the run
		// or accepted Issue revision recorded for this delivery.
		n.DispatchEpoch++
		n.State = NodeAccepted
		n.Reason = manualCompletionReason
		n.AcceptedIssueRevision = issue.Revision
		n.AcceptedRunID = n.RunID
		if err := recordStatusAcceptanceEvidence(ctx, q, n, managed.PlanHash, statusIntent(ctx).Evidence); err != nil {
			return err
		}
	} else {
		status := issuestatus.Effective(ctx, q, issue.WorkspaceID, issue.Status)
		reopened := hasAcceptedResult(n) || (n.State == NodeReview && status != issuestatus.InReview)
		if !reopened && n.Reason != manualBlockReason && n.Reason != "workflow_issue_cancelled" {
			return nil
		}
		if reopened {
			if hasAcceptedResult(n) {
				withdrawn, err := q.SeeyonWithdrawQueuedWorkflowDependents(ctx, db.SeeyonWithdrawQueuedWorkflowDependentsParams{
					WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, SourceNodeID: n.NodeID, SourceRound: n.Round,
				})
				if err != nil {
					return err
				}
				if memo, _ := ctx.Value(issueGuardContextKey{}).(*issueGuardScope); memo != nil {
					memo.withdrawnRuns = withdrawn
				}
			}
			resetRound(&n)
			if err := reactivateCompletedExecution(ctx, q, managed); err != nil {
				return err
			}
		}
		n.State, n.Reason = NodeWaiting, manualReopenReason
		setManualStatus(category, status, &n)
	}
	return settleExplicitStatus(ctx, q, n)
}

func setManualStatus(category, status string, n *db.SeeyonWorkflowNode) {
	switch {
	case category == issuestatus.CategoryClosed:
		n.State, n.Reason = NodeBlocked, "workflow_issue_cancelled"
	case status == issuestatus.Blocked:
		n.State, n.Reason = NodeBlocked, manualBlockReason
	case status == issuestatus.InReview:
		n.State, n.Reason = NodeReview, "workflow_acceptance_required"
	}
}

func settleExplicitStatus(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNode) error {
	if err := q.SeeyonCancelWorkflowDispatchOperations(ctx, db.SeeyonCancelWorkflowDispatchOperationsParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID}); err != nil {
		return err
	}
	if memo, _ := ctx.Value(issueGuardContextKey{}).(*issueGuardScope); memo != nil {
		memo.statusChanged = true
	}
	return putNode(ctx, q, n)
}

// Unstarted, obsolete dispatches must release their queue slots. Started work
// still settles through the runtime and cannot report against the new epoch.
func CancelUnstartedSupersededIssueRuns(ctx context.Context, q *db.Queries, issue db.Issue) ([]db.AgentTaskQueue, error) {
	memo, _ := ctx.Value(issueGuardContextKey{}).(*issueGuardScope)
	if memo == nil || !memo.statusChanged {
		return nil, nil
	}
	runs, err := q.SeeyonCancelUnstartedSupersededIssueRuns(ctx, db.SeeyonCancelUnstartedSupersededIssueRunsParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	return append(memo.withdrawnRuns, runs...), err
}

func reactivateCompletedExecution(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNodeForIssueRow) error {
	if n.ExecutionState != ExecutionCompleted {
		return nil
	}
	d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: n.WorkspaceID, ID: n.DocumentID})
	if err != nil {
		return err
	}
	parent, err := parentState(ctx, q, d)
	if err != nil || parent.Missing || parent.Category == issuestatus.CategoryDone || parent.Category == issuestatus.CategoryClosed {
		return err
	}
	_, err = q.SeeyonApplyWorkflowExecutionCommand(ctx, db.SeeyonApplyWorkflowExecutionCommandParams{
		WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, State: ExecutionActive,
	})
	return err
}
