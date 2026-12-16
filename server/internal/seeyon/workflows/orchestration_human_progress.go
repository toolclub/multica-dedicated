package workflows

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	manualOwnership      = "workflow_manually_released"
	manualReviewRequired = "workflow_acceptance_required"
)

func manualNode(n db.SeeyonWorkflowNode) bool {
	return n.State == NodeReleased || (n.State == NodeRetired && n.Reason == manualOwnership)
}

// Human work has no planned Agent run to finish. A running human node can be
// accepted directly without first making its owner submit an in_review status.
func humanAcceptanceReady(n db.SeeyonWorkflowNode, f db.SeeyonWorkflowExecutionFactsRow) bool {
	if n.State == NodeReleased {
		return n.Reason == manualReviewRequired && IssueBehavior(f) == "done" && !unsettled(f)
	}
	return n.State == NodeRunning && f.AssigneeType.String == "member" && !n.RunID.Valid &&
		!coordinationUnsettled(f) && (IssueBehavior(f) == "todo" || IssueBehavior(f) == "in_progress" || IssueBehavior(f) == "in_review" || IssueBehavior(f) == "done")
}

// Coordinators already possess the same workflow actions via execution APIs.
// Ordinary Issue status commands should not lose that capability on a child.
func coordinatingStatusTask(ctx context.Context, q *db.Queries, task, workspace, document pgtype.UUID) (bool, error) {
	if !task.Valid {
		return false, nil
	}
	doc, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: document, WorkspaceID: workspace})
	if err != nil {
		return false, err
	}
	if !taskMayCoordinateExecution(ctx, q, task, doc) {
		return false, nil
	}
	return taskHasCoordinatorIdentity(ctx, q, doc, task)
}
