package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type conversationConfirmationKey struct{}
type ConversationConfirmation struct {
	DocumentID, ChatID, UserID, ProposalMessageID pgtype.UUID
	PlanHash                                      string
	CredentialConsent                             bool
	Explicit                                      bool
}

// Only the authenticated human send handler can create this context. The model
// later interprets the real message; request headers cannot mint evidence.
func WithConversationConfirmation(ctx context.Context, proof ConversationConfirmation) context.Context {
	return context.WithValue(ctx, conversationConfirmationKey{}, proof)
}

func captureConversationConfirmation(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, user, chat, task pgtype.UUID) error {
	proof, ok := ctx.Value(conversationConfirmationKey{}).(ConversationConfirmation)
	if !ok {
		return nil
	}
	if proof.DocumentID != d.ID || proof.UserID != user || proof.ChatID != chat || !task.Valid {
		return Fail(409, "workflow_confirmation_stale")
	}
	latest, err := q.SeeyonWorkflowProposalStillLatest(ctx, db.SeeyonWorkflowProposalStillLatestParams{MessageID: proof.ProposalMessageID, ChatSessionID: chat, DocumentID: d.ID, CurrentTaskID: task, PlanHash: pgtype.Text{String: proof.PlanHash, Valid: true}})
	if err != nil {
		return err
	}
	if !latest {
		if proof.Explicit {
			return Fail(409, "workflow_confirmation_stale")
		}
		return nil
	}
	if proof.Explicit {
		return ConfirmInTransaction(ctx, q, d.WorkspaceID, d.ID, user, proof.PlanHash, proof.CredentialConsent)
	}
	// A normal chat's consent header only authorizes the chat coordinator.
	// It is never consent to share credentials with every workflow node.
	return q.SeeyonCaptureConversationEvidence(ctx, db.SeeyonCaptureConversationEvidenceParams{TaskID: task, WorkspaceID: d.WorkspaceID, DocumentID: d.ID, UserID: proof.UserID, ProposalMessageID: proof.ProposalMessageID, PlanHash: pgtype.Text{String: proof.PlanHash, Valid: true}, Consent: false})
}

type ConversationEvidence struct {
	MessageID         string `json:"message_id"`
	ProposalMessageID string `json:"proposal_message_id"`
	PlanHash          string `json:"plan_hash"`
}

func conversationEvidence(ctx context.Context, q *db.Queries, ws, id, task pgtype.UUID) (db.SeeyonConversationEvidenceRow, error) {
	evidence, err := q.SeeyonConversationEvidence(ctx, db.SeeyonConversationEvidenceParams{WorkspaceID: ws, DocumentID: id, TaskID: task})
	if errors.Is(err, pgx.ErrNoRows) {
		return evidence, Fail(409, "workflow_confirmation_stale")
	}
	return evidence, err
}

func TaskConversationEvidence(ctx context.Context, q *db.Queries, ws, id, task pgtype.UUID) (*ConversationEvidence, error) {
	evidence, err := q.SeeyonConversationEvidence(ctx, db.SeeyonConversationEvidenceParams{WorkspaceID: ws, DocumentID: id, TaskID: task})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, Fail(503, "workflow_confirmation_unavailable")
	}
	if evidence.ConversationConsumedAt.Valid {
		return nil, nil
	}
	return &ConversationEvidence{MessageID: str(evidence.MessageID), ProposalMessageID: str(evidence.ConversationProposalMessageID), PlanHash: evidence.ConversationPlanHash.String}, nil
}

type ConversationConfirmationChecker func(context.Context, pgtype.UUID, db.SeeyonWorkflowDocument, bool) error

// ConfirmMessage consumes only evidence captured by a human send for this run.
// The model supplies semantic judgement; these gates enforce identity, freshness
// and exactly-once activation independently of its response text.
func (o *Orchestrator) ConfirmMessage(ctx context.Context, ws, id, task pgtype.UUID, messageID, hash string, checker ConversationConfirmationChecker) (ExecutionStatus, error) {
	// Directory checks can revoke credentials and settle tasks. Perform them
	// before taking chat/task locks, then revalidate immutable evidence and
	// the plan under the activation transaction.
	if checker == nil {
		return ExecutionStatus{}, Fail(403, "human_required")
	}
	initial, err := conversationEvidence(ctx, o.Q, ws, id, task)
	if err != nil {
		return ExecutionStatus{}, err
	}
	beforeCheck, err := o.Q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return ExecutionStatus{}, err
	}
	if err = checker(ctx, initial.ConversationUserID, beforeCheck, false); err != nil {
		return ExecutionStatus{}, err
	}
	tx, err := o.TX.Begin(ctx)
	if err != nil {
		return ExecutionStatus{}, err
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	if _, err = q.SeeyonWorkflowLockWorkspace(ctx, ws); err != nil {
		return ExecutionStatus{}, err
	}
	before, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return ExecutionStatus{}, err
	}
	if !before.ChatSessionID.Valid {
		return ExecutionStatus{}, Fail(403, "workflow_task_context_required")
	}
	if _, err = q.SeeyonLockConversationChat(ctx, db.SeeyonLockConversationChatParams{WorkspaceID: ws, ChatSessionID: before.ChatSessionID}); err != nil {
		return ExecutionStatus{}, err
	}
	d, err := q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return ExecutionStatus{}, err
	}
	if err = enabled(ctx, q, ws); err != nil {
		return ExecutionStatus{}, err
	}
	if !d.ChatSessionID.Valid || !taskMayCoordinateExecution(ctx, q, task, d) {
		return ExecutionStatus{}, Fail(403, "workflow_task_context_required")
	}
	evidence, err := conversationEvidence(ctx, q, ws, id, task)
	if err != nil {
		return ExecutionStatus{}, err
	}
	if (messageID != "" && messageID != str(evidence.MessageID)) || hash == "" || hash != evidence.ConversationPlanHash.String {
		return ExecutionStatus{}, Fail(409, "workflow_confirmation_stale")
	}
	_, g, err := appliedPlan(ctx, q, ws, id)
	if err != nil {
		return ExecutionStatus{}, err
	}
	if SemanticPlanHash(d.ProjectID, g) != hash {
		return ExecutionStatus{}, Fail(409, "workflow_plan_changed")
	}

	// A consumed message can acknowledge the same activation, never resume or
	// replan an execution that changed after its original use.
	if !evidence.ConversationConsumedAt.Valid {
		if err = ConfirmInTransaction(ctx, q, ws, id, evidence.ConversationUserID, hash, false); err != nil {
			return ExecutionStatus{}, err
		}
		if err = q.SeeyonConsumeConversationEvidence(ctx, db.SeeyonConsumeConversationEvidenceParams{WorkspaceID: ws, DocumentID: id, TaskID: task}); err != nil {
			return ExecutionStatus{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return ExecutionStatus{}, err
	}
	return o.Status(ctx, ws, id)
}
