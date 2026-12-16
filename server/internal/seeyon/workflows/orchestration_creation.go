package workflows

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ExistingManagedIssue serializes an operation before allocating an Issue
// number. The advisory lock does not invert the core workspace/document locks.
func ExistingManagedIssue(ctx context.Context, q *db.Queries, ws, parent, sourceTask pgtype.UUID, nodeID, creatorType string) (db.Issue, bool, error) {
	op, internal := ctx.Value(managedOperationKey{}).(managedOperation)
	if !internal {
		if parent.Valid {
			parentIssue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: ws, ID: parent})
			if errors.Is(err, pgx.ErrNoRows) {
				// The core Issue service owns the public missing/foreign-parent
				// error contract; this feature hook must not turn it into a 500.
				return db.Issue{}, false, nil
			}
			if err != nil {
				return db.Issue{}, false, err
			}
			n, managed, err := managedNode(ctx, q, parentIssue)
			if err != nil {
				return db.Issue{}, false, err
			}
			if managed {
				if n.State != NodeRunning && n.State != NodeReview {
					supplemental, err := supplementalWorkflowRun(ctx, q, sourceTask)
					if err != nil {
						return db.Issue{}, false, err
					}
					if n.State != NodeAccepted || !supplemental || creatorType != "agent" {
						return db.Issue{}, false, Fail(409, "workflow_node_not_runnable")
					}
				}
				if creatorType == "agent" {
					if err := managedRunMatches(ctx, q, n, sourceTask); err != nil {
						return db.Issue{}, false, err
					}
				}
			}
		}
		if creatorType == "agent" && !parent.Valid {
			var document pgtype.UUID
			if selection, ok := ctx.Value(selectionKey{}).(selection); ok && uid(selection.ID).Valid {
				document = uid(selection.ID)
			} else if sourceTask.Valid {
				snapshot, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, sourceTask)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return db.Issue{}, false, err
				}
				document = snapshot.DocumentID
			}
			if document.Valid {
				d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: document})
				if err != nil {
					return db.Issue{}, false, err
				}
				if d.OrchestrationRequired {
					return db.Issue{}, false, Fail(409, "workflow_managed_creation_required")
				}
			}
		}
		if !parent.Valid || (nodeID == "" && creatorType != "agent") {
			return db.Issue{}, false, nil
		}
		docs, err := q.SeeyonFindWorkflowContext(ctx, db.SeeyonFindWorkflowContextParams{WorkspaceID: ws, IssueID: parent})
		if err != nil {
			return db.Issue{}, false, err
		}
		for _, d := range docs {
			if d.OrchestrationRequired {
				return db.Issue{}, false, Fail(409, "workflow_managed_creation_required")
			}
			_, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: d.ID})
			if err == nil {
				return db.Issue{}, false, Fail(409, "workflow_managed_creation_required")
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return db.Issue{}, false, err
			}
		}
		return db.Issue{}, false, nil
	}
	if (op.kind != OperationCreate && op.kind != OperationCreateParent) || op.node != nodeID {
		return db.Issue{}, false, Fail(409, "workflow_operation_mismatch")
	}
	key := fmt.Sprintf("workflow-create:%s:%s:%s:%s:%d", str(ws), str(op.document), op.kind, op.node, op.round)
	if err := q.SeeyonLockWorkflowCreation(ctx, key); err != nil {
		return db.Issue{}, false, err
	}
	e, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: op.document})
	if err != nil {
		return db.Issue{}, false, err
	}
	if op.kind == OperationCreateParent && (op.generation < 1 || op.generation != e.Generation) {
		return db.Issue{}, false, Fail(409, "workflow_stale_dispatch")
	}
	if e.State != ExecutionActive || !e.ConfirmedBy.Valid {
		return db.Issue{}, false, Fail(409, "workflow_execution_not_active")
	}
	d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: op.document})
	if err != nil {
		return db.Issue{}, false, err
	}
	if d.DeletedAt.Valid || !d.ActiveRevision.Valid {
		return db.Issue{}, false, Fail(409, "workflow_plan_changed")
	}
	r, err := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
	if err != nil {
		return db.Issue{}, false, err
	}
	g, err := DecodeGraph(r.Graph)
	if err != nil {
		return db.Issue{}, false, err
	}
	if SemanticPlanHash(d.ProjectID, g) != e.PlanHash {
		return db.Issue{}, false, Fail(409, "workflow_plan_changed")
	}
	existing := d.IssueID
	if op.kind == OperationCreate {
		if !parent.Valid || d.IssueID != parent {
			return db.Issue{}, false, Fail(409, "workflow_parent_required")
		}
		nodes, err := q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: d.ID})
		if err != nil {
			return db.Issue{}, false, err
		}
		found := false
		for _, n := range nodes {
			if n.NodeID == nodeID && n.Round == op.round {
				if op.epoch < 1 || n.DispatchEpoch != op.epoch {
					return db.Issue{}, false, Fail(409, "workflow_stale_dispatch")
				}
				existing, found = n.IssueID, true
				break
			}
		}
		if !found {
			return db.Issue{}, false, Fail(409, "workflow_stale_round")
		}
	} else if parent.Valid || nodeID != "" {
		return db.Issue{}, false, Fail(409, "workflow_operation_mismatch")
	}
	if !existing.Valid {
		return db.Issue{}, false, nil
	}
	issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: existing, WorkspaceID: ws})
	return issue, err == nil, err
}

// CaptureManagedIssue writes the durable binding in the Issue transaction.
func CaptureManagedIssue(ctx context.Context, q *db.Queries, issue db.Issue) (bool, error) {
	op, ok := ctx.Value(managedOperationKey{}).(managedOperation)
	if !ok {
		return false, nil
	}
	if op.kind == OperationCreateParent {
		d, err := q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: issue.WorkspaceID, ID: op.document})
		if err != nil {
			return false, err
		}
		execution, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: issue.WorkspaceID, DocumentID: op.document})
		if err != nil {
			return false, err
		}
		if op.generation < 1 || execution.Generation != op.generation {
			return false, Fail(409, "workflow_stale_dispatch")
		}
		if d.IssueID.Valid && d.IssueID != issue.ID {
			return false, Fail(409, "workflow_already_bound")
		}
		if err := bindProject(ctx, q, &d, issue.ID); err != nil {
			return false, err
		}
		d.IssueID = issue.ID
		_, err = save(ctx, q, d)
		return true, err
	}
	if op.kind != OperationCreate || issue.Status != "backlog" {
		return false, Fail(409, "workflow_operation_mismatch")
	}
	_, err := q.SeeyonBindWorkflowNodeIssue(ctx, db.SeeyonBindWorkflowNodeIssueParams{WorkspaceID: issue.WorkspaceID, DocumentID: op.document, NodeID: op.node, Round: op.round, DispatchEpoch: op.epoch, IssueID: issue.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, Fail(409, "workflow_stale_dispatch")
	}
	return false, err
}
