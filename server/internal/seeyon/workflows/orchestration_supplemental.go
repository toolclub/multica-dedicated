package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Supplemental work retains the accepted round without acquiring authority to
// reopen it. The durable binding also fences queued work after explicit rework.
func supplementalWorkflowRun(ctx context.Context, q *db.Queries, task pgtype.UUID) (bool, error) {
	if !task.Valid {
		return false, nil
	}
	run, err := q.SeeyonGetWorkflowRun(ctx, task)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return run.Supplemental, err
}

func supplementalTrigger(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNodeForIssueRow, node Node, p db.CreateAgentTaskParams, trigger managedTaskTrigger) (bool, error) {
	if !supplementalNodeAllowed(n.State) {
		return false, nil
	}
	if p.RerunOfTaskID.Valid {
		if n.State == NodeAccepted || n.StatusDisposition == statusDeferred {
			return true, nil
		}
		return supplementalWorkflowRun(ctx, q, p.RerunOfTaskID)
	}
	source := p.DelegatedFromTaskID
	if raw, ok := ctx.Value(taskSelectionKey{}).(string); ok && raw != "" {
		source = uid(raw)
	}
	inherited, err := supplementalWorkflowRun(ctx, q, source)
	if err != nil || inherited {
		return inherited, err
	}
	if !p.TriggerCommentID.Valid && managedOperationMatches(ctx, n.DocumentID, n.NodeID, n.Round, n.DispatchEpoch, OperationStart) {
		return false, nil
	}
	if n.State == NodeAccepted || (n.StatusDisposition == statusDeferred && p.TriggerCommentID.Valid) {
		return true, nil
	}
	// Native collaboration triggers do not acquire the planned executor's turn.
	// Keep a matching worker's existing progress/reporting semantics intact.
	err = managedTaskAssignee(ctx, q, node, p.AgentID, p.SquadID)
	var failure *Failure
	if errors.As(err, &failure) && failure.ErrorCode == "workflow_assignee_mismatch" {
		return true, nil
	}
	if err != nil || n.State != NodeReview || trigger != managedTaskOrdinary || !p.TriggerCommentID.Valid || p.IssueID != n.IssueID || source.Valid {
		return false, err
	}
	// A member can ask the original worker to record approval after delivery.
	// Counting that reply as more implementation makes it block its own acceptance.
	status, err := q.SeeyonWorkflowMemberReplyIssueStatus(ctx, db.SeeyonWorkflowMemberReplyIssueStatusParams{
		WorkspaceID: n.WorkspaceID, IssueID: n.IssueID, CommentID: p.TriggerCommentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return issuestatus.Effective(ctx, q, n.WorkspaceID, status) == issuestatus.Done, nil
}

func supplementalNodeAllowed(state string) bool {
	return state == NodeWaiting || state == NodeReady || state == NodeRunning || state == NodeReview || state == NodeAccepted || state == NodeBlocked
}

// PreserveSupplementalIssueStatus is for native lifecycle adapters after their
// ordinary authorization/report guard. Delegated Issues own their own progress;
// discussion on a planned node never acquires that node's delivery state.
func PreserveSupplementalIssueStatus(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (bool, error) {
	supplemental, err := supplementalWorkflowRun(ctx, q, task.ID)
	if err != nil || !supplemental || !task.IssueID.Valid {
		return false, err
	}
	issue, err := q.GetIssue(ctx, task.IssueID)
	if err != nil {
		return false, err
	}
	n, managed, err := managedNode(ctx, q, issue)
	if err != nil || !managed || n.IssueID != task.IssueID {
		return false, err
	}
	if err := managedRunMatches(ctx, q, n, task.ID); err != nil {
		return false, err
	}
	return true, nil
}

func supplementalExecutionAllowed(state string) bool {
	return state == ExecutionActive || state == ExecutionPaused || state == ExecutionCompleted
}

func contributorFollowupCanResume(n db.SeeyonWorkflowNodeForIssueRow) bool {
	return n.State == NodeBlocked && n.Reason == "workflow_run_failed" && n.AcceptedIssueRevision == 0 && !n.AcceptedRunID.Valid
}

func validateNamedWorkflowRerun(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNodeForIssueRow, issue db.Issue, taskID pgtype.UUID) (db.AgentTaskQueue, error) {
	task, err := q.GetAgentTask(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (task.IssueID != issue.ID || task.WorkspaceID != issue.WorkspaceID)) {
		return task, Fail(409, "workflow_run_not_bound")
	}
	if err != nil {
		return task, err
	}
	if err := managedRunMatches(ctx, q, n, task.ID); err != nil {
		var failure *Failure
		if errors.As(err, &failure) {
			switch failure.ErrorCode {
			case "workflow_stale_round", "workflow_stale_dispatch", "workflow_run_not_bound":
				return task, Fail(409, "workflow_rerun_source_changed")
			}
		}
		return task, err
	}
	return task, nil
}

func resumeContributorFollowup(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNodeForIssueRow, task db.AgentTaskQueue) error {
	node, err := q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID})
	if err != nil {
		return err
	}
	node, err = NextNode(node, Node{}, NodeEvent{Kind: NodeFollowUpStarted})
	if err != nil {
		return err
	}
	if node.RunID.Valid {
		primary, err := q.GetAgentTask(ctx, node.RunID)
		if err != nil {
			return err
		}
		if primary.AgentID == task.AgentID {
			node.RunID = task.ID
		}
	}
	return putNode(ctx, q, node)
}

// Physical liveness still includes supplements for deletion/rework safety.
// Accepted dependencies, however, are not invalidated by additional discussion.
func coordinationUnsettled(f db.SeeyonWorkflowExecutionFactsRow) bool {
	return f.UnsettledRuns > f.SupplementalRuns
}
