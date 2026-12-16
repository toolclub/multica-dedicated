package workflows

import (
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	NodeWaiting        = "waiting"
	NodeReady          = "ready"
	NodeRunning        = "running"
	NodeReview         = "review"
	NodeAccepted       = "accepted"
	NodeBlocked        = "blocked"
	NodeRetired        = "retired"
	NodeReleased       = "released"
	ExecutionActive    = "active"
	ExecutionPaused    = "paused"
	ExecutionCompleted = "completed"
)

type NodeEventKind string

const (
	NodeConfirm           NodeEventKind = "confirm"
	NodeRetire            NodeEventKind = "retire"
	NodeRework            NodeEventKind = "rework"
	NodeDepsSatisfied     NodeEventKind = "deps_satisfied"
	NodeDepsUnsatisfied   NodeEventKind = "deps_unsatisfied"
	NodeStartCommitted    NodeEventKind = "start_committed"
	NodeIssueReview       NodeEventKind = "issue_review"
	NodeIssueDone         NodeEventKind = "issue_done"
	NodeAcceptCommitted   NodeEventKind = "accept_committed"
	NodeFollowUpStarted   NodeEventKind = "follow_up_started"
	NodeRunFailed         NodeEventKind = "run_failed"
	NodeIssueCancelled    NodeEventKind = "issue_cancelled"
	NodeIssueDeleted      NodeEventKind = "issue_deleted"
	NodeRetryRound        NodeEventKind = "retry_round"
	NodeTakeover          NodeEventKind = "takeover"
	NodeTakeoverRequested NodeEventKind = "takeover_requested"
	NodeAcceptedChanged   NodeEventKind = "accepted_changed"
)

const NodeReintroduce NodeEventKind = "reintroduce"
const NodeTakeoverRetry NodeEventKind = "takeover_retry"

type NodeEvent struct {
	Kind      NodeEventKind
	Agent     bool
	Unsettled bool
	Reason    string
}

func NextNode(n db.SeeyonWorkflowNode, def Node, ev NodeEvent) (db.SeeyonWorkflowNode, error) {
	invalid := func() (db.SeeyonWorkflowNode, error) { return n, Fail(409, "workflow_transition_invalid") }
	// Taking manual control is not revoked by a later plan or upstream rework.
	if n.State == NodeReleased && ev.Kind == NodeRework {
		return n, nil
	}
	if n.State == NodeReleased && ev.Kind == NodeRetire {
		n.State, n.Reason = NodeRetired, manualOwnership
		n.DispatchEpoch++
		return n, nil
	}
	if n.State == NodeRetired && n.Reason == manualOwnership && ev.Kind == NodeReintroduce {
		n.State = NodeReleased
		return n, nil
	}
	previousEpoch := n.DispatchEpoch
	if n.DispatchEpoch < 1 {
		n.DispatchEpoch = 1
	}
	from := n.State
	if from == NodeBlocked && hasAcceptedResult(n) && (ev.Kind == NodeRetryRound || ev.Kind == NodeTakeover || ev.Kind == NodeTakeoverRequested) {
		return n, Fail(409, "workflow_rework_required")
	}
	known := from == NodeWaiting || from == NodeReady || from == NodeRunning || from == NodeReview || from == NodeAccepted || from == NodeBlocked || from == NodeRetired || from == NodeReleased
	if ev.Kind != NodeConfirm && !known {
		return invalid()
	}
	switch ev.Kind {
	case NodeConfirm:
		if from != "" {
			return invalid()
		}
		n.State = NodeWaiting
		n.Round = 1
	case NodeRetire:
		if from == NodeRetired {
			return invalid()
		}
		n.DispatchEpoch++
		n.State = NodeRetired
		n.Reason = "workflow_node_retired"
	case NodeReintroduce:
		if from != NodeRetired || ev.Unsettled {
			return invalid()
		}
		resetRound(&n)
	case NodeRework:
		if from == NodeRetired || ev.Unsettled {
			return invalid()
		}
		resetRound(&n)
	case NodeDepsSatisfied, NodeDepsUnsatisfied:
		if from != NodeWaiting && from != NodeReady {
			return invalid()
		}
		n.State = NodeWaiting
		if ev.Kind == NodeDepsSatisfied {
			n.State = NodeReady
		}
		n.Reason = ev.Reason
	case NodeStartCommitted:
		if from != NodeReady {
			return invalid()
		}
		n.State = NodeRunning
		n.Reason = ""
	case NodeIssueReview:
		if from != NodeRunning && from != NodeReview {
			return invalid()
		}
		n.State = NodeReview
		n.Reason = "workflow_acceptance_required"
	case NodeIssueDone:
		if from != NodeRunning && from != NodeReview {
			return invalid()
		}
		n.State = NodeAccepted
		n.Reason = ""
		if ev.Agent || def.RequiresConfirmation {
			n.State = NodeReview
			n.Reason = "workflow_acceptance_required"
		}
	case NodeAcceptCommitted:
		if from != NodeReview {
			return invalid()
		}
		n.State = NodeAccepted
		n.Reason = ""
	case NodeFollowUpStarted:
		if from != NodeReview && !(from == NodeBlocked && n.Reason == "workflow_run_failed" && !hasAcceptedResult(n)) {
			return invalid()
		}
		n.State = NodeRunning
		n.Reason = "workflow_waiting_for_execution"
	case NodeRunFailed, NodeIssueCancelled:
		if from == NodeAccepted || from == NodeRetired || from == NodeReleased {
			return invalid()
		}
		n.State = NodeBlocked
		n.Reason = ev.Reason
	case NodeIssueDeleted:
		if from != NodeAccepted && from != NodeRetired && from != NodeReleased {
			return invalid()
		}
		n.DispatchEpoch++
		n.IssueID = pgtype.UUID{}
		n.RunID = pgtype.UUID{}
	case NodeRetryRound:
		if from != NodeBlocked || ev.Unsettled {
			return invalid()
		}
		n.DispatchEpoch++
		n.State = NodeReady
		n.Reason = ""
		n.RunID = pgtype.UUID{}
		n.DispatchedIssueRevision = 0
	case NodeTakeoverRequested:
		if (from != NodeWaiting && from != NodeReady && from != NodeBlocked) || ev.Unsettled {
			return invalid()
		}
		n.DispatchEpoch++
		n.State = NodeBlocked
		n.Reason = ReasonTakeoverPending
	case NodeTakeoverRetry:
		if from != NodeBlocked || ev.Unsettled {
			return invalid()
		}
		if hasAcceptedResult(n) {
			return n, Fail(409, "workflow_rework_required")
		}
		n.Reason = ReasonTakeoverPending
	case NodeTakeover:
		if (from != NodeWaiting && from != NodeReady && from != NodeBlocked) || ev.Unsettled {
			return invalid()
		}
		n.State = NodeReleased
		n.Reason = manualOwnership
	case NodeAcceptedChanged:
		if from != NodeAccepted {
			return invalid()
		}
		n.State = NodeBlocked
		n.Reason = "workflow_accepted_result_changed"
	default:
		return invalid()
	}
	if n.DispatchEpoch != previousEpoch || (n.StatusDisposition == statusDeferred && n.State != NodeReview) || (n.StatusDisposition == statusAcceptedPreserved && n.State != NodeAccepted) {
		n.StatusDisposition = ""
	}
	return n, nil
}

type ExecutionEventKind string

const (
	ExecutionConfirm       ExecutionEventKind = "confirm"
	ExecutionReplan        ExecutionEventKind = "replan"
	ExecutionPause         ExecutionEventKind = "pause"
	ExecutionResume        ExecutionEventKind = "resume"
	ExecutionRework        ExecutionEventKind = "rework"
	ExecutionAllAccepted   ExecutionEventKind = "all_accepted"
	ExecutionParentClosed  ExecutionEventKind = "parent_closed"
	ExecutionParentDeleted ExecutionEventKind = "parent_deleted"
)

type ExecutionEvent struct {
	Kind        ExecutionEventKind
	PlanChanged bool
}

func NextExecution(e db.SeeyonWorkflowExecution, ev ExecutionEvent) (db.SeeyonWorkflowExecution, error) {
	invalid := func() (db.SeeyonWorkflowExecution, error) { return e, Fail(409, "workflow_transition_invalid") }
	known := e.State == ExecutionActive || e.State == ExecutionPaused || e.State == ExecutionCompleted
	if ev.Kind != ExecutionConfirm && !known {
		return invalid()
	}
	switch ev.Kind {
	case ExecutionConfirm:
		if e.State != "" {
			return invalid()
		}
		e.State = ExecutionActive
	case ExecutionReplan:
		if e.State != ExecutionPaused {
			e.State = ExecutionActive
		}
		e.Reason = ""
	case ExecutionPause:
		if e.State != ExecutionActive {
			return invalid()
		}
		e.State = ExecutionPaused
	case ExecutionResume:
		if e.State != ExecutionPaused || ev.PlanChanged || e.Reason == "workflow_parent_missing" {
			return invalid()
		}
		e.State = ExecutionActive
		e.Reason = ""
	case ExecutionRework:
		if e.State != ExecutionPaused {
			e.State = ExecutionActive
		}
	case ExecutionAllAccepted:
		if e.State != ExecutionActive {
			return invalid()
		}
		e.State = ExecutionCompleted
	case ExecutionParentClosed:
		if e.State == ExecutionCompleted {
			return e, nil
		}
		e.State = ExecutionPaused
		e.Reason = "workflow_parent_closed"
	case ExecutionParentDeleted:
		if e.State == ExecutionCompleted {
			return e, nil
		}
		e.State = ExecutionPaused
		e.Reason = "workflow_parent_missing"
	default:
		return invalid()
	}
	return e, nil
}

func hasAcceptedResult(n db.SeeyonWorkflowNode) bool {
	return n.AcceptedIssueRevision > 0 || n.AcceptedRunID.Valid
}
