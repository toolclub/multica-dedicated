package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func managedParent(ctx context.Context, q *db.Queries, issue db.Issue) (db.SeeyonWorkflowDocument, db.SeeyonWorkflowExecution, bool, error) {
	documents, err := q.SeeyonFindWorkflowContext(ctx, db.SeeyonFindWorkflowContextParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil {
		return db.SeeyonWorkflowDocument{}, db.SeeyonWorkflowExecution{}, false, err
	}
	for _, document := range documents {
		execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: issue.WorkspaceID, DocumentID: document.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			if document.OrchestrationRequired {
				return document, execution, false, nil
			}
			continue
		}
		return document, execution, err == nil, err
	}
	return db.SeeyonWorkflowDocument{}, db.SeeyonWorkflowExecution{}, false, nil
}

func guardManagedParentUpdate(ctx context.Context, q *db.Queries, current db.Issue, p db.UpdateIssueParams) error {
	document, execution, managed, err := managedParent(ctx, q, current)
	if err != nil {
		return err
	}
	if op, ok := ctx.Value(managedOperationKey{}).(managedOperation); ok && op.kind == OperationReopenParent {
		if op.document != document.ID || op.node != "" {
			return Fail(409, "workflow_operation_mismatch")
		}
		locked, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: current.WorkspaceID, DocumentID: document.ID})
		if err != nil {
			return err
		}
		if op.generation < 1 || op.generation != locked.Generation {
			return Fail(409, "workflow_stale_dispatch")
		}
	}
	if !managed {
		if document.OrchestrationRequired && p.SourceTaskID.Valid && p.Status.Valid {
			category, err := issuestatus.CategoryWithError(ctx, q, current.WorkspaceID, p.Status.String)
			if err != nil {
				return err
			}
			if category == issuestatus.CategoryDone {
				return Fail(409, "workflow_plan_confirmation_required")
			}
		}
		return nil
	}
	if p.SourceTaskID.Valid && !taskMayEditReference(ctx, q, p.SourceTaskID, document) {
		return Fail(403, "workflow_task_context_required")
	}
	if !p.Status.Valid {
		return nil
	}
	category, err := issuestatus.CategoryWithError(ctx, q, current.WorkspaceID, p.Status.String)
	if err != nil {
		return err
	}
	if category != issuestatus.CategoryDone {
		return nil
	}
	// Serialize closing the parent against a new rework round. Rework reads
	// parent facts without taking its row lock, preserving issue -> execution.
	execution, err = q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: current.WorkspaceID, DocumentID: document.ID})
	if err != nil {
		return err
	}
	graph, err := DecodeGraph(execution.Graph)
	if err != nil {
		return err
	}
	nodes, err := q.SeeyonLockWorkflowExecutionNodes(ctx, db.SeeyonLockWorkflowExecutionNodesParams{WorkspaceID: current.WorkspaceID, DocumentID: document.ID})
	if err != nil {
		return err
	}
	facts, err := executionFacts(ctx, q, current.WorkspaceID, nodes)
	if err != nil {
		return err
	}
	projected := dependencyProjection(graph, nodes, facts)
	byID := map[string]db.SeeyonWorkflowNode{}
	for _, n := range projected {
		byID[n.NodeID] = n
	}
	byIssue := map[string]db.SeeyonWorkflowExecutionFactsRow{}
	for _, f := range facts {
		byIssue[str(f.ID)] = f
	}
	if len(graph.Nodes) == 0 {
		return Fail(409, "workflow_children_pending")
	}
	for _, planned := range graph.Nodes {
		n, ok := byID[planned.ID]
		if !ok || n.State != NodeAccepted {
			return Fail(409, "workflow_children_pending")
		}
		if ready, _ := dependencyReady(graph, projected, facts, n.NodeID); !ready && !manuallyCompleted(n) {
			return Fail(409, "workflow_children_pending")
		}
		if !n.IssueID.Valid {
			if n.AcceptedIssueRevision > 0 {
				continue
			}
			return Fail(409, "workflow_children_pending")
		}
		fact, ok := byIssue[str(n.IssueID)]
		if !ok || (IssueBehavior(fact) != "done" && !acceptancePreservedInCategory(n.StatusDisposition, fact.Category)) || coordinationUnsettled(fact) || fact.ProjectID != document.ProjectID {
			return Fail(409, "workflow_children_pending")
		}
		originalReleased := false
		for _, original := range nodes {
			if original.NodeID == n.NodeID {
				originalReleased = original.State == NodeReleased
			}
		}
		if !originalReleased && !manuallyCompleted(n) && !assigneeMatches(planned, fact) {
			return Fail(409, "workflow_children_pending")
		}
	}

	return nil
}

func recordManagedParentUpdate(ctx context.Context, q *db.Queries, issue db.Issue) error {
	document, _, managed, err := managedParent(ctx, q, issue)
	if err != nil || !managed {
		return err
	}
	category, err := issuestatus.CategoryWithError(ctx, q, issue.WorkspaceID, issue.Status)
	if err != nil {
		return err
	}
	if category != issuestatus.CategoryClosed {
		return nil
	}
	execution, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: issue.WorkspaceID, DocumentID: document.ID})
	if err != nil {
		return err
	}
	if execution.State == ExecutionPaused {
		return nil
	}
	next, err := NextExecution(execution, ExecutionEvent{Kind: ExecutionParentClosed})
	if err != nil {
		return err
	}
	_, err = q.SeeyonSetWorkflowExecutionState(ctx, db.SeeyonSetWorkflowExecutionStateParams{WorkspaceID: issue.WorkspaceID, DocumentID: document.ID, State: next.State, Reason: next.Reason})
	return err
}
