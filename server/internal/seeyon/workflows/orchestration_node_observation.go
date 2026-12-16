package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type nodeCommandObservationKey struct{}
type nodeCommandObservation struct {
	round              int32
	epoch              int64
	issueRevision      int64
	amendment          bool
	nodeOnly           bool
	observedDownstream []string
}

func nodeOnlyRequested(ctx context.Context) bool {
	seen, _ := ctx.Value(nodeCommandObservationKey{}).(nodeCommandObservation)
	return seen.nodeOnly
}

// Compare the preview against the locked plan. An omitted preview preserves
// older clients. A preview with no successors is a deliberate empty set.
func limitReworkScope(ctx context.Context, root string, graph Graph) (context.Context, bool) {
	seen, _ := ctx.Value(nodeCommandObservationKey{}).(nodeCommandObservation)
	if seen.nodeOnly || seen.amendment || seen.observedDownstream == nil {
		return ctx, false
	}
	visible := map[string]bool{root: true}
	for _, id := range seen.observedDownstream {
		visible[id] = true
	}
	for _, id := range AffectedNodes(graph, root) {
		if !visible[id] {
			seen.nodeOnly = true
			return context.WithValue(ctx, nodeCommandObservationKey{}, seen), true
		}
	}
	return ctx, false
}

func (o *Orchestrator) reworkReceipt(ctx context.Context, ws, id pgtype.UUID, reduced bool) (ExecutionStatus, error) {
	status, err := o.Status(ctx, ws, id)
	status.ReworkScopeReduced = reduced
	return status, err
}

func reworkTargets(g Graph, nodeID string, nodeOnly bool) []string {
	if !nodeOnly {
		return AffectedNodes(g, nodeID)
	}
	for _, node := range g.Nodes {
		if node.ID == nodeID {
			return []string{nodeID}
		}
	}
	return nil
}

// WithNodeCommandObservation carries the clicked node's optional observation.
// Older clients retain their execution-version request identity below.
func WithNodeCommandObservation(ctx context.Context, round int32, epoch int64) context.Context {
	return context.WithValue(ctx, nodeCommandObservationKey{}, nodeCommandObservation{round: round, epoch: epoch})
}

// nodeCommandMerged recognizes work already covered by another request. A
// workspace-wide version change alone is not a conflict for this node.
func nodeCommandMerged(ctx context.Context, q *db.Queries, ws, id pgtype.UUID, nodeID string, version int64) (bool, error) {
	if nodeID == "" {
		return false, nil
	}
	if observed, ok := ctx.Value(nodeCommandObservationKey{}).(nodeCommandObservation); ok && (observed.round > 0 || observed.epoch > 0) {
		node, err := q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: id, NodeID: nodeID})
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return observed.round > 0 && observed.round != node.Round || observed.epoch > 0 && observed.epoch != node.DispatchEpoch, nil
	}
	rows, err := q.SeeyonWorkflowNodeChangeReceipts(ctx, db.SeeyonWorkflowNodeChangeReceiptsParams{WorkspaceID: ws, DocumentID: id, NodeID: nodeID})
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.Kind == operationPlanUpdate && row.State != OperationCompleted {
			continue
		}
		changed := row.NodeChangeVersion
		if changed == 0 {
			// Existing receipts predate the explicit version field; their durable key
			// retains the command's observed version. Do not create a parallel ledger.
			pieces := strings.Split(row.OperationKey, ":")
			var value string
			switch row.Kind {
			case OperationRework:
				if len(pieces) > 1 {
					value = pieces[1]
				}
			case OperationRetry, OperationTakeover:
				if len(pieces) > 1 {
					value = pieces[len(pieces)-1]
				}
			case operationPlanUpdate:
				if len(pieces) > 2 {
					value = pieces[2]
				}
			}
			old, err := strconv.ParseInt(value, 10, 64)
			if err == nil {
				changed = old + 1
			}
		}
		if changed > version {
			return true, nil
		}
	}
	return false, nil
}

// Delivery, dispatch and consumed input records survive changes in display
// state. A legacy node missing its input snapshot still restarts if it has
// evidence that this round was assigned or worked.
func reworkRestartsRound(n db.SeeyonWorkflowNode) bool {
	if n.State != NodeWaiting && n.State != NodeReady || n.RunID.Valid || n.DispatchedIssueRevision > 0 || hasAcceptedResult(n) {
		return true
	}
	if len(n.InputRounds) == 0 {
		return false
	}
	var consumed map[string]int32
	return json.Unmarshal(n.InputRounds, &consumed) != nil || len(consumed) > 0
}

func requestNodeRework(n db.SeeyonWorkflowNode, definition Node, downstream, nodeOnly bool, facts []db.SeeyonWorkflowExecutionFactsRow) (db.SeeyonWorkflowNode, error) {
	next, err := restartDelivery(n, definition, downstream, facts)
	next.RetainedFromRound = 0
	if err == nil && nodeOnly {
		// Bind the exception to prior rounds actually consumed by other nodes.
		// A normal rework, plan invalidation or status reopen clears it.
		next.RetainedFromRound = n.RetainedFromRound
		if next.RetainedFromRound == 0 {
			next.RetainedFromRound = n.Round
		}
	}
	return next, err
}

// A pending successor still awaits its first delivery for this round. Fence
// any outstanding create/start intent and re-evaluate its dependencies, but
// do not invent an earlier delivery by advancing the business round number.
func restartDelivery(n db.SeeyonWorkflowNode, definition Node, downstream bool, facts []db.SeeyonWorkflowExecutionFactsRow) (db.SeeyonWorkflowNode, error) {
	if manualNode(n) {
		n.State = NodeReleased
		// Later native completion must not carry input revisions from an
		// older blocked attempt or an earlier manual review.
		n.InputRounds = []byte("{}")
		// A changed upstream cannot reuse a completed manual decision.
		// Unfinished work continues in place with its current owner.
		for _, fact := range facts {
			if fact.ID == n.IssueID && IssueBehavior(fact) == "done" && n.Reason != manualReviewRequired {
				resetRound(&n)
				n.State, n.Reason = NodeReleased, manualReviewRequired
				break
			}
		}
		return n, nil
	}
	if !reworkRestartsRound(n) {
		if downstream {
			n.DispatchEpoch++
			n.State, n.Reason = NodeWaiting, "workflow_rework_pending"
			return n, nil
		}
		if n.Round > 1 {
			return n, nil
		}
	}
	return NextNode(n, definition, NodeEvent{Kind: NodeRework})
}

func reworkParent(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument) (parentFact, error) {
	if !d.IssueID.Valid {
		return parentFact{}, nil
	}
	parent, err := parentState(ctx, q, d)
	if err == nil && parent.Missing {
		err = Fail(409, "workflow_parent_missing")
	}
	if err == nil && parent.Category == issuestatus.CategoryClosed {
		err = Fail(409, "workflow_parent_closed")
	}
	return parent, err
}

// Only a requested root owns a return-to-work decision. Descendants also
// receive its instructions, but they do not each acquire a new review request.
func pendingReworkDelivery(n db.SeeyonWorkflowNode, note workflowReworkNote, fact db.SeeyonWorkflowExecutionFactsRow, runStatus string) bool {
	if n.Round < 2 || note.AffectedRounds[n.NodeID] != n.Round || len(note.Reasons) == 0 || hasAcceptedResult(n) {
		return false
	}
	switch n.State {
	case NodeWaiting, NodeReady:
		return true
	case NodeRunning:
		if !fact.ID.Valid {
			return false
		}
		behavior := IssueBehavior(fact)
		if fact.Revision > n.DispatchedIssueRevision && (behavior == "in_review" || behavior == "done" || behavior == "cancelled") {
			return false
		}
		if !n.RunID.Valid {
			return fact.AssigneeType.String == "member"
		}
		if runStatus == RunCompleted {
			return coordinationUnsettled(fact)
		}
		return runStatus != "" && runStatus != RunFailed && runStatus != RunCancelled
	}
	return false
}

func reworkAmendmentKey(ctx context.Context, version int64, nodeID, reason string, round int32, epoch int64) string {
	seen, _ := ctx.Value(nodeCommandObservationKey{}).(nodeCommandObservation)
	return fmt.Sprintf("%s:amend:%d:%d:%d", reworkRequestKey(version, nodeID, reason), round, epoch, seen.issueRevision)
}

// Keep the currently scheduled correction (and its exact dispatch) when the
// new request has no newer delivery to invalidate. The execution lock also
// serializes this decision with stop/adoption and start-operation creation.
func coalesceRework(ctx context.Context, q *db.Queries, ex db.SeeyonWorkflowExecution, user pgtype.UUID, nodeID, reason string, version int64, delivery *reworkSupplement) (bool, error) {
	reason = strings.TrimSpace(reason)
	row, pending, exists, err := pendingPlanUpdate(ctx, q, ex.WorkspaceID, ex.DocumentID)
	if err != nil {
		return false, err
	}
	updating := exists && stringIn(pending.Affected, nodeID)
	seen, _ := ctx.Value(nodeCommandObservationKey{}).(nodeCommandObservation)
	if seen.amendment {
		n, err := q.SeeyonLockWorkflowExecutionNode(ctx, db.SeeyonLockWorkflowExecutionNodeParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, NodeID: nodeID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		// A late amendment belongs to the observed work. Do not restart it or
		// transfer the request to a different round or a replacement plan.
		key := reworkAmendmentKey(ctx, version, nodeID, reason, seen.round, seen.epoch)
		archived := n.NodeID == "" || (seen.round > 0 && seen.round != n.Round) || n.State == NodeReleased || n.State == NodeRetired
		// A queued rework may still be waiting for an earlier accepted result
		// to settle. Only that explicit pending request can change its scope.
		if archived || (updating && len(pending.ReworkReasons[nodeID]) == 0) || (!updating && (n.State == NodeAccepted || hasAcceptedResult(n))) {
			return true, recordMergedReworkRequest(ctx, q, ex, user, nodeID, reason, key, seen.round, seen.epoch, true, nil)
		}
		if !updating {
			return true, mergeCurrentNodeReworkReason(ctx, q, ex, user, nodeID, reason, key, delivery)
		}
	}
	if updating {
		if len(pending.ReworkReasons[nodeID]) == 0 {
			return false, nil
		}
		// Old readers show the last scalar reason while newer readers show
		// the full set attached to this root.
		pending.ReworkReason = reason
		if !stringIn(pending.ReworkReasons[nodeID], reason) {
			pending.ReworkReasons[nodeID] = append(pending.ReworkReasons[nodeID], reason)
		}
		if _, err := includePlanUpdateCaller(ctx, q, &pending, stampOperationActor(ctx, WorkflowOperation{OriginatorID: user})); err != nil {
			return false, err
		}
		raw, err := json.Marshal(pending)
		if err != nil {
			return false, err
		}
		if err = q.SeeyonSetWorkflowPlanUpdatePayload(ctx, db.SeeyonSetWorkflowPlanUpdatePayloadParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, OperationKey: row.OperationKey, Payload: raw, Error: row.Error}); err != nil {
			return false, err
		}
		return true, recordMergedReworkRequest(ctx, q, ex, user, nodeID, reason, reworkRequestKey(version, nodeID, reason), 0, 0, true, nil)
	}
	stale, err := nodeCommandMerged(ctx, q, ex.WorkspaceID, ex.DocumentID, nodeID, version)
	if err != nil {
		return false, err
	}
	_, notes := splitWorkflowReworkContext(ex.RequestContext)
	note := notes[nodeID]
	if !stale && len(note.Reasons) == 0 {
		return false, nil
	}
	n, err := q.SeeyonLockWorkflowExecutionNode(ctx, db.SeeyonLockWorkflowExecutionNodeParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, NodeID: nodeID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if n.State == NodeReleased || n.State == NodeRetired || n.State == NodeAccepted {
		return false, nil
	}
	key := reworkRequestKey(version, nodeID, reason)
	if !stale {
		var fact db.SeeyonWorkflowExecutionFactsRow
		var state string
		if n.State == NodeRunning {
			facts, err := executionFacts(ctx, q, ex.WorkspaceID, []db.SeeyonWorkflowNode{n})
			if err != nil {
				return false, err
			}
			if len(facts) > 0 {
				fact = facts[0]
			}
			if n.RunID.Valid {
				run, err := q.SeeyonLatestWorkflowNodeRun(ctx, db.SeeyonLatestWorkflowNodeRunParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch, PrimaryRunID: n.RunID})
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return false, err
				}
				state = run.Status
			}
		}
		if !pendingReworkDelivery(n, note, fact, state) {
			return false, nil
		}
		key = reworkAmendmentKey(ctx, version, nodeID, reason, n.Round, n.DispatchEpoch)
	}
	return true, mergeCurrentNodeReworkReason(ctx, q, ex, user, nodeID, reason, key, delivery)
}

// A correction remains visible on the current round when another request has
// already advanced it. The supplement and the amended scope commit together.
func mergeCurrentNodeReworkReason(ctx context.Context, q *db.Queries, ex db.SeeyonWorkflowExecution, user pgtype.UUID, nodeID, reason, key string, delivery *reworkSupplement) error {
	nodes, err := q.SeeyonLockWorkflowExecutionNodes(ctx, db.SeeyonLockWorkflowExecutionNodesParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID})
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if node.NodeID != nodeID {
			continue
		}
		graph, err := DecodeGraph(ex.Graph)
		if err != nil {
			return err
		}
		updated := mergeWorkflowReworkContext(ex.RequestContext, ex.RequestContext, graph, nodes, map[string][]string{nodeID: {reason}})
		if updated != ex.RequestContext {
			if err := q.SeeyonSetWorkflowRequestContext(ctx, db.SeeyonSetWorkflowRequestContextParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, RequestContext: updated}); err != nil {
				return err
			}
			if err := delivery.enqueue(ctx, q, node, user, reason); err != nil {
				return err
			}
		}
		return recordMergedReworkRequest(ctx, q, ex, user, nodeID, reason, key, node.Round, node.DispatchEpoch, true, delivery)

	}
	return nil
}

func reworkRequestKey(version int64, nodeID, reason string) string {
	return fmt.Sprintf("rework:%d:%s:%x", version, nodeID, sha256.Sum256([]byte(strings.Join(strings.Fields(reason), " "))))
}

func reworkRequestRecorded(ctx context.Context, q *db.Queries, ws, id pgtype.UUID, version int64, nodeID, reason string) (bool, error) {
	row, err := q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: reworkRequestKey(version, nodeID, reason)})
	if err == nil {
		return row.Kind == OperationRework, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	// An amendment from an identified delivery can be replayed after the
	// node submitted its work. A fresh inspection of that work has a new
	// Issue revision and may legitimately return it for the same reason.
	if seen, ok := ctx.Value(nodeCommandObservationKey{}).(nodeCommandObservation); ok && seen.round > 0 && seen.epoch > 0 && seen.issueRevision > 0 {
		_, err := q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: reworkAmendmentKey(ctx, version, nodeID, reason, seen.round, seen.epoch)})
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
	} else {
		recorded, err := q.SeeyonHasUnversionedWorkflowAmendment(ctx, db.SeeyonHasUnversionedWorkflowAmendmentParams{WorkspaceID: ws, DocumentID: id, NodeID: nodeID, KeyPrefix: reworkRequestKey(version, nodeID, reason) + ":amend:"})
		if err != nil || recorded {
			return recorded, err
		}
	}
	// Older direct-rework receipts used only version and node as their key.
	row, err = q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: fmt.Sprintf("rework:%d:%s", version, nodeID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var payload struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		return false, nil
	}
	return row.Kind == OperationRework && strings.Join(strings.Fields(payload.Reason), " ") == strings.Join(strings.Fields(reason), " "), nil
}

func recordMergedReworkRequest(ctx context.Context, q *db.Queries, ex db.SeeyonWorkflowExecution, user pgtype.UUID, nodeID, reason, key string, round int32, epoch int64, amendment bool, delivery *reworkSupplement) error {
	payload, _ := json.Marshal(operationAudit(ctx, user, map[string]any{"reason": reason, "node_id": nodeID, "dispatch_epoch": epoch, "merged": true, "node_only": nodeOnlyRequested(ctx), "request_only": true, "amendment": amendment}))
	if _, err := q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, NodeID: nodeID, Round: round, Kind: OperationRework, OperationKey: key, Payload: payload}); err != nil {
		return err
	}
	result := []byte("{}")
	if delivery != nil && delivery.TaskID != "" {
		result, _ = json.Marshal(delivery)
	} else if delivery == nil && amendment && round > 0 {
		// An archived request has a receipt but no eligible attempt. A
		// queued request instead has no delivery key and joins the claim.
		result = []byte(`{"delivery_task_id":null}`)
	}
	return q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ex.WorkspaceID, DocumentID: ex.DocumentID, OperationKey: key, Result: result})
}
