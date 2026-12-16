package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	statusOnly              = "status_only"
	statusAdvance           = "advance"
	statusDeferred          = "deferred"
	statusAcceptedPreserved = "accepted_preserved"
)

// Only a live board column may keep a prior acceptance. Recheck the actual
// category at the dependency boundary in case a native automation changed it.
func acceptancePreservedInCategory(disposition, category string) bool {
	normalized, _ := issuestatus.ParseCategory(category)
	return disposition == statusAcceptedPreserved && (normalized == issuestatus.CategoryStarted || normalized == issuestatus.CategoryUnstarted)
}

// StatusIntent augments an explicit Issue status write. Absence preserves the
// original native status semantics, including manual completion before inputs.
type StatusIntent struct {
	DocumentID    string              `json:"workflow_document_id,omitempty"`
	NodeID        string              `json:"workflow_node_id,omitempty"`
	Evidence      *AcceptanceEvidence `json:"acceptance_evidence,omitempty"`
	Mode          string              `json:"workflow_status_intent,omitempty"`
	Round         int32               `json:"workflow_node_round,omitempty"`
	IssueRevision int64               `json:"workflow_issue_revision,omitempty"`
	Epoch         int64               `json:"workflow_dispatch_epoch,omitempty"`
}
type statusIntentKey struct{}
type statusWrite struct {
	intent         StatusIntent
	boardOnlyIssue pgtype.UUID
}

// BoardOnlyStatusWritten prevents the native status-triggered run for exactly
// the managed Issue whose decision was committed. Plain Issues in a batch keep
// their normal run behavior.
func BoardOnlyStatusWritten(ctx context.Context, issue pgtype.UUID) bool {
	w, _ := ctx.Value(statusIntentKey{}).(*statusWrite)
	return w != nil && w.boardOnlyIssue == issue
}

func (intent StatusIntent) observed() bool {
	return intent.DocumentID != "" || intent.NodeID != "" || intent.Round != 0 || intent.Epoch != 0
}

func (intent StatusIntent) Context(ctx context.Context, status *string) (context.Context, error) {
	if intent == (StatusIntent{}) {
		return ctx, nil
	}
	if status == nil || (intent.Mode != statusOnly && intent.Mode != statusAdvance) || intent.Round < 0 || intent.Epoch < 0 || intent.IssueRevision < 0 || (intent.Evidence != nil && intent.Mode != statusAdvance) {
		return ctx, errors.New("workflow_status_intent requires a status and must be status_only or advance")
	}
	return context.WithValue(ctx, statusIntentKey{}, &statusWrite{intent: intent}), nil
}

func statusIntent(ctx context.Context) StatusIntent {
	if w, _ := ctx.Value(statusIntentKey{}).(*statusWrite); w != nil {
		return w.intent
	}
	return StatusIntent{}
}

func checkStatusObservation(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNodeForIssueRow, current db.Issue, p db.UpdateIssueParams) error {
	intent := statusIntent(ctx)
	if (intent.DocumentID != "" && intent.DocumentID != str(n.DocumentID)) || (intent.NodeID != "" && intent.NodeID != n.NodeID) {
		return Fail(409, "workflow_binding_changed")
	}

	if intent.Round != 0 && n.Round != intent.Round {
		return Fail(409, "workflow_stale_round")
	}
	// Only a new acceptance consumes a delivery. Reopens, board-only writes,
	// and a lost response replayed after acceptance do not review new work.
	if intent.Mode == statusAdvance && n.State != NodeAccepted && intent.IssueRevision > 0 && current.Revision != intent.IssueRevision {
		category, err := issuestatus.CategoryWithError(ctx, q, current.WorkspaceID, p.Status.String)
		if err != nil {
			return err
		}
		if category == issuestatus.CategoryDone {
			return Fail(409, "workflow_acceptance_stale")
		}
	}
	if intent.Epoch == 0 || n.DispatchEpoch == intent.Epoch {
		return nil
	}
	// A lost response can repeat the exact write. Permit its no-op without
	// letting a prior decision change the newer round's state or Issue status.
	if p.Status.String == current.Status && ((intent.Mode == statusOnly && n.StatusDisposition == statusDeferred) ||
		(intent.Mode == statusAdvance && n.State == NodeAccepted && n.StatusDisposition == "")) {
		return nil
	}
	return Fail(409, "workflow_stale_dispatch")
}

func recordStatusDisposition(ctx context.Context, q *db.Queries, issue db.Issue, managed db.SeeyonWorkflowNodeForIssueRow, n db.SeeyonWorkflowNode, category string) (bool, error) {
	intent := statusIntent(ctx)
	done := category == issuestatus.CategoryDone
	if intent.Mode == statusOnly && (done || n.StatusDisposition == statusDeferred || (n.State == NodeAccepted && category != issuestatus.CategoryClosed)) {
		ctx.Value(statusIntentKey{}).(*statusWrite).boardOnlyIssue = issue.ID
	}

	if intent.Mode == statusOnly && done && n.State != NodeAccepted {
		if n.StatusDisposition == statusDeferred {
			return true, nil
		}
		n.StatusDisposition = statusDeferred
		n.State, n.Reason = NodeReview, "workflow_acceptance_required"
		n.DispatchEpoch++
		return true, settleExplicitStatus(ctx, q, n)
	}
	if n.StatusDisposition == statusDeferred {
		if done {
			if intent.Mode != statusAdvance {
				return true, nil
			}
			return true, recordExplicitNodeStatus(ctx, q, issue, managed, n, category)
		}
		// Withdrawing an unaccepted delivery resumes this same work round.
		// Reacquire dispatch against current dependencies after old work settles.
		n.StatusDisposition = ""
		n.State, n.Reason = NodeWaiting, manualReopenReason
		n.DispatchedIssueRevision = 0
		n.RunID = pgtype.UUID{}
		n.DispatchEpoch++
		setManualStatus(category, issuestatus.Effective(ctx, q, issue.WorkspaceID, issue.Status), &n)
		return true, settleExplicitStatus(ctx, q, n)
	}
	if n.State == NodeAccepted {
		if done && n.StatusDisposition == statusAcceptedPreserved {
			n.StatusDisposition = ""
			return true, putNode(ctx, q, n)
		}
		if !done && category != issuestatus.CategoryClosed && intent.Mode == statusOnly {
			if n.StatusDisposition == statusAcceptedPreserved {
				return true, nil
			}
			n.StatusDisposition = statusAcceptedPreserved
			return true, putNode(ctx, q, n)
		}
		if n.StatusDisposition == statusAcceptedPreserved && intent.Mode == statusAdvance {
			return true, recordExplicitNodeStatus(ctx, q, issue, managed, n, category)
		}
	}
	return false, nil
}
