package workflows

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (o *Orchestrator) Takeover(ctx context.Context, ws, id, user pgtype.UUID, version int64, nodeID string) (ExecutionStatus, error) {
	return o.nodeCommand(ctx, ws, id, user, version, nodeID, NodeTakeover)
}
func (o *Orchestrator) Retry(ctx context.Context, ws, id, user pgtype.UUID, version int64, nodeID string) (ExecutionStatus, error) {
	return o.nodeCommand(ctx, ws, id, user, version, nodeID, NodeRetryRound)
}
func (o *Orchestrator) nodeCommand(ctx context.Context, ws, id, user pgtype.UUID, version int64, nodeID string, kind NodeEventKind) (ExecutionStatus, error) {
	tx, err := o.TX.Begin(ctx)
	if err != nil {
		return ExecutionStatus{}, err
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	ex, err := lockConfirmedExecution(ctx, q, ws, id)
	if err != nil {
		return ExecutionStatus{}, err
	}
	if merged, err := nodeCommandMerged(ctx, q, ws, id, nodeID, version); err != nil {
		return ExecutionStatus{}, err
	} else if merged {
		_ = tx.Rollback(ctx)
		return o.Status(ctx, ws, id)
	}
	d, g, err := appliedExecutionPlan(ctx, q, ex)
	if err != nil {
		return ExecutionStatus{}, err
	}
	if SemanticPlanHash(d.ProjectID, g) != ex.PlanHash {
		return ExecutionStatus{}, Fail(409, "workflow_plan_changed")
	}
	pending, err := q.SeeyonWorkflowPlanUpdateAffectsNode(ctx, db.SeeyonWorkflowPlanUpdateAffectsNodeParams{WorkspaceID: ws, DocumentID: id, NodeID: nodeID})
	if err != nil {
		return ExecutionStatus{}, err
	}
	if pending {
		return ExecutionStatus{}, Fail(409, reasonPlanUpdatePending)
	}
	if ex.State == ExecutionCompleted {
		return ExecutionStatus{}, Fail(409, "workflow_execution_completed")
	}
	if err = ensureNoWorkingOperation(ctx, q, ws, id); err != nil {
		return ExecutionStatus{}, err
	}
	nodes, err := q.SeeyonLockWorkflowExecutionNodes(ctx, db.SeeyonLockWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: id})
	if err != nil {
		return ExecutionStatus{}, err
	}
	facts, err := executionFacts(ctx, q, ws, nodes)
	if err != nil {
		return ExecutionStatus{}, err
	}
	var current db.SeeyonWorkflowNode
	found := false
	for _, n := range nodes {
		if n.NodeID == nodeID {
			current = n
			found = true
			break
		}
	}
	if !found {
		return ExecutionStatus{}, Fail(404, "workflow_node_not_found")
	}
	var def Node
	for _, n := range g.Nodes {
		if n.ID == nodeID {
			def = n
			break
		}
	}
	if current.State == NodeBlocked && hasAcceptedResult(current) {
		return ExecutionStatus{}, Fail(409, "workflow_rework_required")
	}
	if current.Reason == ReasonTakeoverPending {
		return ExecutionStatus{}, Fail(409, "workflow_operation_in_progress")
	}
	for _, fact := range facts {
		if fact.ID == current.IssueID && unsettled(fact) {
			return ExecutionStatus{}, Fail(409, "workflow_execution_unsettled")
		}
	}
	var next db.SeeyonWorkflowNode
	if kind == NodeTakeover {
		next, err = takeoverNode(current, def)
	} else {
		next, err = retryNode(current, def, g, nodes, facts)
	}
	if err != nil {
		return ExecutionStatus{}, err
	}
	if err = putNode(ctx, q, next); err != nil {
		return ExecutionStatus{}, err
	}
	if err = q.SeeyonCancelWorkflowDispatchOperations(ctx, db.SeeyonCancelWorkflowDispatchOperationsParams{WorkspaceID: ws, DocumentID: id, NodeID: nodeID}); err != nil {
		return ExecutionStatus{}, err
	}
	if err = recordNodeCommand(ctx, q, d, ex, next, user, kind); err != nil {
		return ExecutionStatus{}, err
	}
	if err = q.SeeyonBumpWorkflowExecutionVersion(ctx, db.SeeyonBumpWorkflowExecutionVersionParams{WorkspaceID: ws, DocumentID: id}); err != nil {
		return ExecutionStatus{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ExecutionStatus{}, err
	}
	return o.Status(ctx, ws, id)
}
func takeoverNode(n db.SeeyonWorkflowNode, def Node) (db.SeeyonWorkflowNode, error) {
	if !n.IssueID.Valid {
		return n, Fail(409, "workflow_issue_missing")
	}
	return NextNode(n, def, NodeEvent{Kind: NodeTakeoverRequested})
}
func retryNode(n db.SeeyonWorkflowNode, def Node, g Graph, nodes []db.SeeyonWorkflowNode, facts []db.SeeyonWorkflowExecutionFactsRow) (db.SeeyonWorkflowNode, error) {
	if ready, _ := dependencyReady(g, nodes, facts, n.NodeID); !ready {
		return n, Fail(409, "workflow_inputs_stale")
	}
	return NextNode(n, def, NodeEvent{Kind: NodeRetryRound})
}
func recordNodeCommand(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, ex db.SeeyonWorkflowExecution, n db.SeeyonWorkflowNode, user pgtype.UUID, kind NodeEventKind) error {
	key := fmt.Sprintf("retry:%s:%d", n.NodeID, ex.Version)
	opKind := OperationRetry
	raw, _ := json.Marshal(operationAudit(ctx, user, map[string]any{"actor_id": str(user), "node_id": n.NodeID, "plan_hash": ex.PlanHash, "node_change_version": ex.Version + 1}))
	if kind == NodeTakeover {
		opKind = OperationTakeover
		key = fmt.Sprintf("takeover:%s:%d:%d", n.NodeID, n.Round, ex.Version)
		raw, _ = json.Marshal(stampOperationActor(ctx, WorkflowOperation{Key: key, WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch, Generation: ex.Generation, Kind: opKind, OriginatorID: user, IssueID: n.IssueID, ParentIssueID: d.IssueID, ProjectID: d.ProjectID, PlanHash: ex.PlanHash}))
	}
	if _, err := q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, OperationKey: key, NodeID: n.NodeID, Round: n.Round, Kind: opKind, Payload: raw}); err != nil {
		return err
	}
	if kind == NodeRetryRound {
		return q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, OperationKey: key, Result: []byte("{}")})
	}
	return nil
}

// RetryAbandoned grants one explicit human attempt without recycling the lease
// fencing counter or inventing a new idempotency receipt for an uncertain result.
func (o *Orchestrator) RetryAbandoned(ctx context.Context, ws, id, user pgtype.UUID, version int64) (ExecutionStatus, error) {
	tx, e := o.TX.Begin(ctx)
	if e != nil {
		return ExecutionStatus{}, e
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	ex, e := lockConfirmedExecution(ctx, q, ws, id)
	if e != nil {
		return ExecutionStatus{}, e
	}
	if version > 0 && version != ex.Version {
		return ExecutionStatus{}, Fail(409, "workflow_execution_version_conflict")
	}
	if ex.Reason == "workflow_parent_missing" {
		return ExecutionStatus{}, Fail(409, "workflow_parent_missing")
	}
	d, g, e := appliedPlan(ctx, q, ws, id)
	if e != nil {
		return ExecutionStatus{}, e
	}
	if SemanticPlanHash(d.ProjectID, g) != ex.PlanHash {
		return ExecutionStatus{}, Fail(409, "workflow_plan_changed")
	}
	nodes, e := q.SeeyonLockWorkflowExecutionNodes(ctx, db.SeeyonLockWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return ExecutionStatus{}, e
	}
	restored, e := q.SeeyonRetryAbandonedWorkflowOperations(ctx, db.SeeyonRetryAbandonedWorkflowOperationsParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return ExecutionStatus{}, e
	}
	if len(restored) > 0 {
		keys := []string{}
		for _, op := range restored {
			keys = append(keys, op.OperationKey)
			if op.Kind == OperationTakeover {
				for _, n := range nodes {
					if n.NodeID == op.NodeID && n.Round == op.Round {
						next, err := NextNode(n, Node{}, NodeEvent{Kind: NodeTakeoverRetry})
						if err != nil {
							return ExecutionStatus{}, err
						}
						if err = putNode(ctx, q, next); err != nil {
							return ExecutionStatus{}, err
						}
					}
				}
			}
		}
		key := fmt.Sprintf("retry_operations:%d", ex.Version)
		raw, _ := json.Marshal(operationAudit(ctx, user, map[string]any{"actor_id": str(user), "operation_keys": keys, "plan_hash": ex.PlanHash}))
		if _, e = q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: key, Kind: OperationRetry, Payload: raw}); e != nil {
			return ExecutionStatus{}, e
		}
		if e = q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: key, Result: []byte("{}")}); e != nil {
			return ExecutionStatus{}, e
		}
		if e = q.SeeyonBumpWorkflowExecutionVersion(ctx, db.SeeyonBumpWorkflowExecutionVersionParams{WorkspaceID: ws, DocumentID: id}); e != nil {
			return ExecutionStatus{}, e
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return ExecutionStatus{}, e
	}
	return o.Status(ctx, ws, id)
}
