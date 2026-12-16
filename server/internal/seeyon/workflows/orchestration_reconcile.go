package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Reconcile executes bounded durable operations. Every callback revalidates the
// originator through ordinary admission and must use the operation key as its
// idempotency receipt. Multiple servers may safely attempt the same sweep.
func (o *Orchestrator) Reconcile(ctx context.Context, ws, id pgtype.UUID) (ExecutionStatus, error) {
	if o.Executor == nil {
		return ExecutionStatus{}, Fail(503, "workflow_executor_unavailable")
	}
	for i := 0; i < 32; i++ {
		if err := o.advancePlanUpdate(ctx, ws, id); err != nil {
			return ExecutionStatus{}, err
		}
		claimed, e := o.prepare(ctx, ws, id)
		if e != nil {
			return ExecutionStatus{}, e
		}
		if claimed == nil {
			break
		}
		var operation WorkflowOperation
		if e = json.Unmarshal(claimed.Payload, &operation); e != nil {
			finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err := o.Q.SeeyonFinishWorkflowOperation(finishCtx, db.SeeyonFinishWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: claimed.OperationKey, Attempts: claimed.Attempts, State: OperationAbandoned, Error: "workflow_operation_payload_invalid", Result: []byte("{}")})
			cancel()
			if err != nil {
				return ExecutionStatus{}, err
			}
			continue
		}
		current, err := o.Q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
		if err != nil {
			return ExecutionStatus{}, err
		}
		if current.PlanHash == operation.PlanHash && (current.ConfirmedBy == operation.OriginatorID || planOwnedOperation(operation.Kind)) {
			if planOwnedOperation(operation.Kind) && (operation.OriginatorID != current.ConfirmedBy || operation.CredentialSharingConfirmed != current.CredentialSharingConfirmed) {
				if err := o.Q.SeeyonReauthorizeClaimedWorkflowOperation(ctx, db.SeeyonReauthorizeClaimedWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: operation.Key, Attempts: claimed.Attempts, UserID: current.ConfirmedBy, Consent: current.CredentialSharingConfirmed}); err != nil {
					return ExecutionStatus{}, err
				}
				operation.OriginatorID = current.ConfirmedBy
			}
			operation.CredentialSharingConfirmed = current.CredentialSharingConfirmed
			operation.RequestContext = dispatchWorkflowRequestContext(current.RequestContext, operation.NodeID, operation.Round)
			graph, err := DecodeGraph(current.Graph)
			if err != nil {
				return ExecutionStatus{}, err
			}
			operation.WorkflowDescription = graph.Description
		}
		if operation.CompactIssueBrief && (operation.Kind == OperationCreate || operation.Kind == OperationStart) &&
			operation.Node.Assignee != nil && operation.Node.Assignee.Type == "member" {
			_, notes := splitWorkflowReworkContext(current.RequestContext)
			operation.ReworkRequests = nodeReworkRequests(notes, operation.NodeID, operation.Round)
		}
		result, executeErr := o.Executor.ExecuteWorkflowOperation(ctx, operation)
		if executeErr == nil && (operation.Kind == OperationCreate || operation.Kind == OperationCreateParent) && !result.IssueID.Valid {
			executeErr = Fail(409, "workflow_issue_missing")
		}
		if executeErr == nil && operation.Kind == OperationStart && operation.Node.Assignee != nil && operation.Node.Assignee.Type != "member" && !result.RunID.Valid {
			executeErr = Fail(409, "workflow_run_missing")
		}
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		e = o.finish(finishCtx, *claimed, operation, result, executeErr)
		cancel()
		if e != nil {
			return ExecutionStatus{}, e
		}
		if ctx.Err() != nil {
			return ExecutionStatus{}, ctx.Err()
		}
	}
	return o.Status(ctx, ws, id)
}

func (o *Orchestrator) prepare(ctx context.Context, ws, id pgtype.UUID) (*db.SeeyonWorkflowOperation, error) {
	tx, err := o.TX.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	execution, err := q.SeeyonTryLockWorkflowExecution(ctx, db.SeeyonTryLockWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if execution.State == ExecutionCompleted {
		return nil, nil
	}
	if execution.State == ExecutionPaused {
		return preparePausedTakeover(ctx, q, tx, execution)
	}
	d, g, err := appliedExecutionPlan(ctx, q, execution)
	if err != nil {
		return nil, err
	}
	if SemanticPlanHash(d.ProjectID, g) != execution.PlanHash {
		return nil, nil
	}
	if _, err = q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: ws, UserID: execution.ConfirmedBy}); err != nil {
		return nil, Fail(403, "workflow_originator_required")
	}
	nodes, err := q.SeeyonLockWorkflowExecutionNodes(ctx, db.SeeyonLockWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: id})
	if err != nil {
		return nil, err
	}
	facts, err := executionFacts(ctx, q, ws, nodes)
	if err != nil {
		return nil, err
	}
	if _, err = refreshExecutionNodesFromFacts(ctx, q, g, nodes, facts); err != nil {
		return nil, err
	}
	ops, err := q.SeeyonListWorkflowOperationMetadata(ctx, db.SeeyonListWorkflowOperationMetadataParams{WorkspaceID: ws, DocumentID: id})
	if err != nil {
		return nil, err
	}
	parentDone, settled, err := settleWorkflowParent(ctx, q, d, g, execution, nodes, facts, ops)
	if err != nil {
		return nil, err
	}
	if settled {
		return nil, tx.Commit(ctx)
	}
	claimed, err := claimPendingWorkflowOperation(ctx, q, execution, g, nodes, ops, parentDone)
	if err != nil {
		return nil, err
	}
	if claimed != nil {
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		return claimed, nil
	}
	if parentDone {
		return nil, tx.Commit(ctx)
	}
	operation, next, err := nextWorkflowOperation(ctx, q, d, g, execution, nodes, facts, ops)
	if err != nil {
		return nil, err
	}
	if next.State != execution.State || next.Reason != execution.Reason {
		if err = persistWorkflowState(ctx, q, next); err != nil {
			return nil, err
		}
	}
	if operation.Kind == "" {
		return nil, tx.Commit(ctx)
	}
	for _, existing := range ops {
		if existing.OperationKey == operation.Key && !workflowOperationClaimable(existing.State, existing.Leased) {
			return nil, tx.Commit(ctx)
		}
	}
	raw, err := json.Marshal(operation)
	if err != nil {
		return nil, err
	}
	if _, err = q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: operation.Key, NodeID: operation.NodeID, Round: operation.Round, Kind: operation.Kind, Payload: raw}); err != nil {
		return nil, err
	}
	claimedOp, err := q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: operation.Key})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, tx.Commit(ctx)
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &claimedOp, nil
}
func persistWorkflowState(ctx context.Context, q *db.Queries, next db.SeeyonWorkflowExecution) error {
	_, err := q.SeeyonSetWorkflowExecutionState(ctx, db.SeeyonSetWorkflowExecutionStateParams{WorkspaceID: next.WorkspaceID, DocumentID: next.DocumentID, State: next.State, Reason: next.Reason})
	return err
}
func preparePausedTakeover(ctx context.Context, q *db.Queries, tx pgx.Tx, execution db.SeeyonWorkflowExecution) (*db.SeeyonWorkflowOperation, error) {
	ops, err := q.SeeyonListWorkflowOperationMetadata(ctx, db.SeeyonListWorkflowOperationMetadataParams{WorkspaceID: execution.WorkspaceID, DocumentID: execution.DocumentID})
	if err != nil {
		return nil, err
	}
	for _, op := range ops {
		if op.Kind != OperationTakeover || !workflowOperationClaimable(op.State, op.Leased) {
			continue
		}
		claimed, err := q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: execution.WorkspaceID, DocumentID: execution.DocumentID, OperationKey: op.OperationKey})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		return &claimed, nil
	}
	return nil, nil
}
func settleWorkflowParent(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, g Graph, execution db.SeeyonWorkflowExecution, nodes []db.SeeyonWorkflowNode, facts []db.SeeyonWorkflowExecutionFactsRow, ops []db.SeeyonListWorkflowOperationMetadataRow) (bool, bool, error) {
	if !d.IssueID.Valid {
		return false, false, nil
	}
	fact, err := parentState(ctx, q, d)
	if err != nil {
		return false, false, err
	}
	if fact.Missing {
		next, err := NextExecution(execution, ExecutionEvent{Kind: ExecutionParentDeleted})
		if err != nil {
			return false, false, err
		}
		return false, true, persistWorkflowState(ctx, q, next)
	}
	done := fact.Category == issuestatus.CategoryDone
	canReopen := false
	for _, op := range ops {
		if op.Kind == OperationReopenParent && (op.State == OperationPending || op.State == OperationFailed || op.State == OperationWorking) {
			canReopen = true
		}
	}
	if fact.Category != issuestatus.CategoryClosed && (!done || canReopen) {
		return done, false, nil
	}
	event := ExecutionParentClosed
	if done && allNodesAccepted(g, nodes, facts) {
		event = ExecutionAllAccepted
	}
	next, err := NextExecution(execution, ExecutionEvent{Kind: event})
	if err != nil {
		return done, false, err
	}
	return done, true, persistWorkflowState(ctx, q, next)
}

// A manual dependency is a wait, not a failed dispatch. Check both new starts
// and retries before taking a lease. An already bound run still needs its receipt.
func startWaitsForBlockers(ctx context.Context, q *db.Queries, kind string, n db.SeeyonWorkflowNode) (bool, error) {
	if kind != OperationStart || n.RunID.Valid {
		return false, nil
	}
	return q.HasOpenIssueBlockers(ctx, db.HasOpenIssueBlockersParams{WorkspaceID: n.WorkspaceID, IssueID: n.IssueID})
}

func claimPendingWorkflowOperation(ctx context.Context, q *db.Queries, execution db.SeeyonWorkflowExecution, g Graph, nodes []db.SeeyonWorkflowNode, ops []db.SeeyonListWorkflowOperationMetadataRow, parentDone bool) (*db.SeeyonWorkflowOperation, error) {
	_, update, pending, err := pendingPlanUpdate(ctx, q, execution.WorkspaceID, execution.DocumentID)
	if err != nil {
		return nil, err
	}
	for _, op := range ops {
		if !workflowOperationClaimable(op.State, op.Leased) || op.PlanHash != execution.PlanHash || (parentDone && op.Kind != OperationReopenParent) {
			continue
		}
		if op.NodeID != "" {
			if pending && (stringIn(update.Affected, op.NodeID) || op.Kind == OperationStart && update.awaitsRework(g, op.NodeID)) {
				continue
			}
			valid := false
			for _, n := range nodes {
				if n.NodeID == op.NodeID && n.Round == op.Round && n.DispatchEpoch == op.DispatchEpoch && !terminalNodeState(n.State) && (op.Kind != OperationReviewNotify || n.State == NodeReview) {
					blocked, err := startWaitsForBlockers(ctx, q, op.Kind, n)
					if err != nil {
						return nil, err
					}
					valid = !blocked
					break
				}
			}
			if !valid {
				continue
			}
		}
		claimed, err := q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: execution.WorkspaceID, DocumentID: execution.DocumentID, OperationKey: op.OperationKey})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return &claimed, nil
	}
	return nil, nil
}
func nextWorkflowOperation(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, g Graph, execution db.SeeyonWorkflowExecution, nodes []db.SeeyonWorkflowNode, facts []db.SeeyonWorkflowExecutionFactsRow, ops []db.SeeyonListWorkflowOperationMetadataRow) (WorkflowOperation, db.SeeyonWorkflowExecution, error) {
	ws, id := d.WorkspaceID, d.ID
	operation := WorkflowOperation{Generation: execution.Generation, WorkspaceID: ws, DocumentID: id, OriginatorID: execution.ConfirmedBy, ParentIssueID: d.IssueID, ProjectID: d.ProjectID, PlanHash: execution.PlanHash, CredentialSharingConfirmed: execution.CredentialSharingConfirmed, WorkflowDescription: g.Description, RequestContext: ""}
	_, update, planUpdatePending, err := pendingPlanUpdate(ctx, q, ws, id)
	if err != nil {
		return operation, execution, err
	}
	affected := map[string]bool{}
	if planUpdatePending {
		for _, node := range update.Affected {
			affected[node] = true
		}
	}
	if !d.IssueID.Valid {
		operation.Kind = OperationCreateParent
		operation.Node = Node{Title: d.Name, Description: g.Description}
		operation.Key = fmt.Sprintf("create_parent:%d:%s", execution.Generation, execution.PlanHash)
	} else {
		readiness := indexDependenciesWithFacts(g, nodes, facts)
		unsettledIssues := make(map[pgtype.UUID]bool)
		for _, fact := range facts {
			if coordinationUnsettled(fact) {
				unsettledIssues[fact.ID] = true
			}
		}
		definitions := map[string]Node{}
		for _, n := range g.Nodes {
			definitions[n.ID] = n
		}
		allAccepted := allNodesAccepted(g, nodes, facts)
		for _, n := range nodes {
			if n.State == NodeRetired {
				continue
			}

			if n.State == NodeReleased || n.State == NodeAccepted || n.StatusDisposition == statusDeferred || n.Reason == ReasonTakeoverPending {
				continue
			}
			if affected[n.NodeID] {
				continue
			}
			def, ok := definitions[n.NodeID]
			if !ok {
				continue
			}
			kind := ""
			if !n.IssueID.Valid {
				kind = OperationCreate
			} else if n.State == NodeWaiting || n.State == NodeReady {
				if ready, _ := readiness.ready(n.NodeID); ready && !unsettledIssues[n.IssueID] && !update.awaitsRework(g, n.NodeID) {
					kind = OperationStart
				}
			} else if n.State == NodeReview {
				kind = OperationReviewNotify
				for _, op := range ops {
					if op.Kind == kind && op.NodeID == n.NodeID && op.Round == n.Round && op.State == OperationCompleted {
						kind = ""
						break
					}
				}
			}
			if kind == "" {
				continue
			}
			key := fmt.Sprintf("%s:%s:%d:%d:%d:%s", kind, n.NodeID, n.Round, n.DispatchEpoch, execution.Generation, execution.PlanHash)
			exists := false
			var exhaustedStart string
			for _, op := range ops {
				if op.OperationKey == key || (op.NodeID == n.NodeID && op.Round == n.Round && op.DispatchEpoch == n.DispatchEpoch && op.Kind == kind && op.State != OperationSuperseded) {
					recoverable := op.ExhaustedByRevision || (op.ExhaustedByBlocker && n.DispatchedIssueRevision > 0)
					if recoverable && op.PlanHash == execution.PlanHash && !n.RunID.Valid {
						exhaustedStart = op.OperationKey
						continue
					}
					exists = true
					break
				}
			}
			if exists {
				continue
			}
			blocked, err := startWaitsForBlockers(ctx, q, kind, n)
			if err != nil {
				return operation, execution, err
			}
			if blocked {
				continue
			}
			if exhaustedStart != "" {
				// Replace an exhausted start once, without recycling its lease counter.
				changed, err := q.SeeyonSupersedeBlockedWorkflowStart(ctx, db.SeeyonSupersedeBlockedWorkflowStartParams{WorkspaceID: ws, DocumentID: id, OperationKey: exhaustedStart})
				if err != nil {
					return operation, execution, err
				}
				if changed == 0 {
					continue
				}
				key += ":unblocked"
			}
			operation.Kind = kind
			operation.InputRounds = inputRounds(g, nodes, n.NodeID)
			operation.CompactIssueBrief = compactIssueBriefEnabled(execution.Graph)
			if operation.CompactIssueBrief {
				operation.InputIssueIDs = briefInputIssues(operation.InputRounds, nodes)
			}
			if n.IssueID.Valid {
				issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: ws, ID: n.IssueID})
				if err != nil {
					return operation, execution, err
				}
				operation.IssueRevision = issue.Revision
				if kind == OperationStart && n.DispatchedIssueRevision == 0 {
					operation.StartIssue = snapshotStartIssue(issue, n.Reason == manualReopenReason || exhaustedStart != "")
				}
			}
			operation.DispatchEpoch = n.DispatchEpoch
			operation.NodeID = n.NodeID
			operation.Round = n.Round
			operation.Node = def
			operation.IssueID = n.IssueID
			operation.RunID = n.RunID
			operation.Key = key
			break
		}
		if operation.Kind == "" && allAccepted {
			next, err := NextExecution(execution, ExecutionEvent{Kind: ExecutionAllAccepted})
			if err != nil {
				return operation, execution, err
			}
			execution = next
		}
	}
	return operation, execution, nil
}

func (o *Orchestrator) finish(ctx context.Context, claimed db.SeeyonWorkflowOperation, intent WorkflowOperation, result WorkflowOperationResult, executeErr error) (retErr error) {
	tx, err := o.TX.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	execution, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: intent.WorkspaceID, DocumentID: intent.DocumentID})
	if err != nil {
		return err
	}
	current, err := q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: intent.WorkspaceID, DocumentID: intent.DocumentID, OperationKey: claimed.OperationKey})
	if err != nil {
		return err
	}
	if current.State != OperationWorking || current.Attempts != claimed.Attempts {
		return nil
	}
	if _, err = tx.Exec(ctx, "SAVEPOINT workflow_finish"); err != nil {
		return err
	}
	defer func() {
		var failure *Failure
		if retErr != nil && errors.As(retErr, &failure) {
			retErr = finishOperationFailure(ctx, tx, q, claimed, intent, failure)
		}
	}()
	if execution.State == ExecutionCompleted {
		return Fail(409, "workflow_transition_invalid")
	}
	var node db.SeeyonWorkflowNode
	if intent.NodeID == "" {
		if intent.Generation != execution.Generation {
			return Fail(409, "workflow_stale_dispatch")
		}
	} else {
		node, err = q.SeeyonLockWorkflowExecutionNode(ctx, db.SeeyonLockWorkflowExecutionNodeParams{WorkspaceID: intent.WorkspaceID, DocumentID: intent.DocumentID, NodeID: intent.NodeID})
		if errors.Is(err, pgx.ErrNoRows) {
			return Fail(409, "workflow_stale_dispatch")
		}
		if err != nil {
			return err
		}
		if node.Round != intent.Round || node.DispatchEpoch != intent.DispatchEpoch {
			return Fail(409, "workflow_stale_dispatch")
		}
		if terminalNodeState(node.State) {
			return Fail(409, "workflow_transition_invalid")
		}
	}
	var refusal *Failure
	if intent.Kind == OperationAccept && errors.As(executeErr, &refusal) && refusal.Status == 409 && refusal.ErrorCode == "workflow_acceptance_stale" {
		return refusal
	}
	state, message := OperationCompleted, ""
	if executeErr != nil {
		state = OperationFailed
		message = "workflow_operation_failed"
		var failure *Failure
		if errors.As(executeErr, &failure) {
			message = failure.ErrorCode
		}
		// A blocker can arrive between the claim, the adapter's read and the
		// promotion. Park the same intent until release, without a retry delay.
		if intent.Kind == OperationStart && node.DispatchedIssueRevision == 0 &&
			(message == "workflow_dependencies_not_ready" || message == "revision_conflict") {
			blocked, err := startWaitsForBlockers(ctx, q, intent.Kind, node)
			if err != nil {
				return err
			}
			if blocked {
				state, message = OperationPending, ""
			}
		}
	}
	authorizationRetry := workflowAuthorizationChanged(execution, current, intent, executeErr)
	if authorizationRetry {
		if planOwnedOperation(intent.Kind) {
			if err := q.SeeyonReauthorizeClaimedWorkflowOperation(ctx, db.SeeyonReauthorizeClaimedWorkflowOperationParams{WorkspaceID: intent.WorkspaceID, DocumentID: intent.DocumentID, OperationKey: intent.Key, Attempts: claimed.Attempts, UserID: execution.ConfirmedBy, Consent: execution.CredentialSharingConfirmed}); err != nil {
				return err
			}
		}
		state, message = OperationPending, ""
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if err = q.SeeyonFinishWorkflowOperation(ctx, db.SeeyonFinishWorkflowOperationParams{WorkspaceID: intent.WorkspaceID, DocumentID: intent.DocumentID, OperationKey: intent.Key, Attempts: claimed.Attempts, State: state, Error: message, Result: raw}); err != nil {
		return err
	}
	if intent.NodeID != "" {
		next, err := applyWorkflowOperationResult(ctx, q, node, intent, result, executeErr, message, claimed.Attempts)
		if err != nil {
			return err
		}
		if authorizationRetry && intent.Kind == OperationAccept {
			next.Reason = ReasonAcceptancePending
		}
		if err = putNode(ctx, q, next); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
func finishOperationFailure(ctx context.Context, tx pgx.Tx, q *db.Queries, claimed db.SeeyonWorkflowOperation, intent WorkflowOperation, failure *Failure) error {
	if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT workflow_finish"); err != nil {
		return err
	}
	state := OperationFailed
	switch failure.ErrorCode {
	case "workflow_acceptance_stale", "workflow_transition_invalid", "workflow_stale_dispatch":
		state = OperationSuperseded
	}
	if err := q.SeeyonFinishWorkflowOperation(ctx, db.SeeyonFinishWorkflowOperationParams{WorkspaceID: intent.WorkspaceID, DocumentID: intent.DocumentID, OperationKey: intent.Key, Attempts: claimed.Attempts, State: state, Error: failure.ErrorCode, Result: []byte("{}")}); err != nil {
		return err
	}
	if state == OperationSuperseded && intent.NodeID != "" {
		if err := q.SeeyonSetWorkflowNodeOperationReason(ctx, db.SeeyonSetWorkflowNodeOperationReasonParams{WorkspaceID: intent.WorkspaceID, DocumentID: intent.DocumentID, NodeID: intent.NodeID, Round: intent.Round, DispatchEpoch: intent.DispatchEpoch, Reason: failure.ErrorCode}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
func applyWorkflowOperationResult(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNode, intent WorkflowOperation, result WorkflowOperationResult, executeErr error, message string, attempts int32) (db.SeeyonWorkflowNode, error) {
	if executeErr != nil {
		n.Reason = message
		if intent.Kind == OperationTakeover && attempts < 10 {
			n.Reason = ReasonTakeoverPending
		}
		return n, nil
	}
	n.Reason = ""
	if intent.Kind == OperationReviewNotify {
		n.Reason = "workflow_acceptance_required"
	}
	if result.IssueID.Valid {
		if n.IssueID.Valid && n.IssueID != result.IssueID {
			return n, Fail(409, "workflow_issue_binding_conflict")
		}
		n.IssueID = result.IssueID
	}
	var err error
	switch intent.Kind {
	case OperationTakeover:
		n, err = NextNode(n, intent.Node, NodeEvent{Kind: NodeTakeover})
	case OperationStart:
		n, err = NextNode(n, intent.Node, NodeEvent{Kind: NodeStartCommitted})
		if err != nil {
			return n, err
		}
		if result.RunID.Valid {
			n.RunID = result.RunID
		}
		n.InputRounds, err = json.Marshal(intent.InputRounds)
		if n.DispatchedIssueRevision == 0 {
			n.DispatchedIssueRevision = intent.IssueRevision
		}
	case OperationAccept:
		if n.State != NodeReview {
			return n, Fail(409, "workflow_acceptance_stale")
		}
		facts, factErr := executionFacts(ctx, q, intent.WorkspaceID, []db.SeeyonWorkflowNode{n})
		if factErr != nil {
			return n, factErr
		}
		if len(facts) != 1 || IssueBehavior(facts[0]) != "done" || coordinationUnsettled(facts[0]) {
			return n, Fail(409, "workflow_acceptance_stale")
		}
		n, err = NextNode(n, intent.Node, NodeEvent{Kind: NodeAcceptCommitted})
		if err == nil {
			n.AcceptedRunID = n.RunID
			n.AcceptedIssueRevision = facts[0].Revision
		}
	}
	return n, err
}

func refreshExecutionNodes(ctx context.Context, q *db.Queries, g Graph, nodes []db.SeeyonWorkflowNode) (bool, error) {
	if len(nodes) == 0 {
		return false, nil
	}
	facts, e := executionFacts(ctx, q, nodes[0].WorkspaceID, nodes)
	if e != nil {
		return false, e
	}
	return refreshExecutionNodesFromFacts(ctx, q, g, nodes, facts)
}
func refreshExecutionNodesFromFacts(ctx context.Context, q *db.Queries, g Graph, nodes []db.SeeyonWorkflowNode, facts []db.SeeyonWorkflowExecutionFactsRow) (bool, error) {
	var e error
	byIssue := map[pgtype.UUID]db.SeeyonWorkflowExecutionFactsRow{}
	for _, f := range facts {
		byIssue[f.ID] = f
	}
	definitions := map[string]Node{}
	for _, n := range g.Nodes {
		definitions[n.ID] = n
	}
	readiness := indexDependenciesWithFacts(g, nodes, facts)
	changed := false
	for i := range nodes {
		n := &nodes[i]
		before, _ := json.Marshal(*n)
		if n.State == NodeRetired || n.State == NodeReleased {
			continue
		}
		definition, ok := definitions[n.NodeID]
		if !ok {
			continue
		}
		if n.IssueID.Valid {
			fact, ok := byIssue[n.IssueID]
			if !ok {
				ev := NodeEvent{Kind: NodeRunFailed, Reason: "workflow_issue_missing"}
				if n.State == NodeAccepted {
					ev.Kind = NodeAcceptedChanged
				}
				next, err := NextNode(*n, definition, ev)
				if err != nil {
					return false, err
				}
				*n = next
				n.Reason = "workflow_issue_missing"
			} else if n.StatusDisposition == statusDeferred {
				// Issue.done is a board-only decision for this round, not delivery evidence.
				continue
			} else if n.State == NodeRunning || n.State == NodeReview {
				if coordinationUnsettled(fact) && n.State == NodeReview {
					next, err := NextNode(*n, definition, NodeEvent{Kind: NodeFollowUpStarted})
					if err != nil {
						return false, err
					}
					*n = next
				}
				if !coordinationUnsettled(fact) {
					runComplete := !n.RunID.Valid && definition.Assignee != nil && definition.Assignee.Type == "member"
					if !n.RunID.Valid && !runComplete {
						n.Reason = "workflow_run_missing"
					}
					if n.RunID.Valid {
						run, err := q.SeeyonLatestWorkflowNodeRun(ctx, db.SeeyonLatestWorkflowNodeRunParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch, PrimaryRunID: n.RunID})
						if err != nil && !errors.Is(err, pgx.ErrNoRows) {
							return false, err
						}
						if err == nil {
							n.RunID = run.ID
							runComplete = run.Status == RunCompleted
							if run.Status == RunFailed || run.Status == RunCancelled {
								next, err := NextNode(*n, definition, NodeEvent{Kind: NodeRunFailed, Reason: "workflow_run_failed"})
								if err != nil {
									return false, err
								}
								*n = next
							}
						}
					}
					if runComplete && definition.Assignee != nil && definition.Assignee.Type == "squad" {
						failed, err := q.SeeyonWorkflowNodeHasFailedContributor(ctx, db.SeeyonWorkflowNodeHasFailedContributorParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch})
						if err != nil {
							return false, err
						}
						if failed {
							runComplete = false
							next, err := NextNode(*n, definition, NodeEvent{Kind: NodeRunFailed, Reason: "workflow_run_failed"})
							if err != nil {
								return false, err
							}
							*n = next
						}
					}
					if IssueBehavior(fact) == "cancelled" {
						next, err := NextNode(*n, definition, NodeEvent{Kind: NodeIssueCancelled, Reason: "workflow_issue_cancelled"})
						if err != nil {
							return false, err
						}
						*n = next
					} else if runComplete && fact.Revision > n.DispatchedIssueRevision {
						if IssueBehavior(fact) == "done" || IssueBehavior(fact) == "in_review" {
							kind := NodeIssueDone
							if IssueBehavior(fact) == "in_review" {
								kind = NodeIssueReview
							}
							next, err := NextNode(*n, definition, NodeEvent{Kind: kind, Agent: definition.Assignee != nil && definition.Assignee.Type != "member"})
							if err != nil {
								return false, err
							}
							*n = next
							if n.State == NodeAccepted {
								n.AcceptedRunID = n.RunID
								n.AcceptedIssueRevision = fact.Revision
							}
						}
					}
					if runComplete && n.State == NodeRunning {
						n.Reason = "workflow_waiting_for_issue_update"
					}
				}
			} else if n.State == NodeAccepted {
				if n.StatusDisposition == statusAcceptedPreserved && IssueBehavior(fact) == "done" {
					n.StatusDisposition = ""
				}
				if (!acceptancePreservedInCategory(n.StatusDisposition, fact.Category) && IssueBehavior(fact) != "done" && IssueBehavior(fact) != "in_review") || (!manuallyCompleted(*n) && !assigneeMatches(definition, fact)) {
					next, err := NextNode(*n, definition, NodeEvent{Kind: NodeAcceptedChanged})
					if err != nil {
						return false, err
					}
					*n = next
				}
			}
		}
		if n.State == NodeWaiting || n.State == NodeReady {
			ready, reason := readiness.ready(n.NodeID)
			kind := NodeDepsUnsatisfied
			if ready {
				kind = NodeDepsSatisfied
				reason = n.Reason
				if reason == "workflow_waiting_for_predecessor" || reason == "workflow_rework_pending" {
					reason = ""
				}
			}
			if n.Reason == manualReopenReason {
				reason = manualReopenReason
			}
			next, err := NextNode(*n, definition, NodeEvent{Kind: kind, Reason: reason})
			if err != nil {
				return false, err
			}
			*n = next
		}
		after, _ := json.Marshal(*n)
		if string(before) != string(after) {
			changed = true
			if e = putNode(ctx, q, *n); e != nil {
				return false, e
			}
		}
	}
	return changed, nil
}

func workflowOperationClaimable(state string, leased bool) bool {
	return !leased && (state == OperationPending || state == OperationWorking || state == OperationFailed)
}
