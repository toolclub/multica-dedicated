package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	"github.com/multica-ai/multica/server/internal/seeyon/executionlease"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var ErrLDAPExecutionStopPending = errors.New("previous execution lost its lease; waiting for its stop receipt")

func (s *TaskService) ldapRetryCredentialOverlay(ctx context.Context, parent db.AgentTaskQueue, agent db.Agent) ([]byte, []variables.AuditUse, bool) {
	if receipt, ok := executionlease.ReceiptFromContext(ctx); ok && ldapauth.Only() &&
		parent.Status == "cancelled" && parent.FailureReason.String == executionlease.FailureLeaseLapsed &&
		parent.RuntimeID == receipt.RuntimeID && parent.DispatchedAt.Valid && parent.DispatchedAt.Time.Equal(receipt.DispatchedAt) {
		// Native terminal triggers removed the sealed values at expiry. Reuse
		// orphan recovery's resolver for the same originator; never switch owners.
		return s.reconstitutedRetryCredentialOverlay(ctx, parent, agent)
	}
	return s.inheritRetryCredentialOverlay(ctx, parent, agent)
}

func (s *TaskService) recoverLDAPLeaseStoppedTasks(ctx context.Context, q *db.Queries, runtimeID pgtype.UUID, rows []db.AgentTaskQueue) ([]db.AgentTaskQueue, error) {
	if !ldapauth.Only() {
		return rows, nil
	}
	runtime, err := q.GetAgentRuntime(ctx, runtimeID)
	if err != nil {
		return nil, err
	}
	recovered, err := executionlease.RecoverStopped(ctx, q, runtime.WorkspaceID, runtimeID)
	if err != nil {
		return nil, err
	}
	return append(rows, recovered...), nil
}

func (s *TaskService) ldapReceiptRetryEligible(ctx context.Context, reason string, task db.AgentTaskQueue) bool {
	if reason == executionlease.FailureLeaseLapsed {
		if task.LdapStopAckAt.Valid {
			return retryEligible(reason, task)
		}
		receipt, ok := executionlease.ReceiptFromContext(ctx)
		if !ok || task.RuntimeID != receipt.RuntimeID || !task.DispatchedAt.Valid || !task.DispatchedAt.Time.Equal(receipt.DispatchedAt) {
			return false
		}
		// The real receipt is written in the failure transaction, not here.
		task.LdapStopAckAt.Valid = true
	}
	return retryEligible(reason, task)
}

// ExpireLDAPExecutionLease uses native cancellation side effects but never
// invents a stop receipt. Replacement work stays blocked until proven stopped.
func (s *TaskService) ExpireLDAPExecutionLease(ctx context.Context, candidate executionlease.Candidate) error {
	changed := false
	_, err := s.CancelTaskWithResult(ctx, candidate.Task.ID, CancelTaskOptions{
		ClientSupportsDraftRestore: true,
		ErrorMessage:               "Connection to the execution machine was interrupted. Waiting for its stop receipt before recovery.",
		FailureReason:              executionlease.FailureLeaseLapsed,
		beforeLeaseCancel: func(ctx context.Context, q *db.Queries) error {
			_, err := executionlease.LockExpired(ctx, q, candidate)
			return err
		},
		afterLeaseCancel: func(ctx context.Context, q *db.Queries) error {
			if err := executionlease.MarkStopPending(ctx, q, candidate); err != nil {
				return err
			}
			changed = true
			return nil
		},
	})
	if err == nil && !changed {
		return pgx.ErrNoRows
	}
	return err
}

func (s *TaskService) guardLDAPExecutionRecovery(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) error {
	if !ldapauth.Only() {
		return nil
	}
	conflict, err := q.SeeyonHasExecutionLeaseConflict(ctx, db.SeeyonHasExecutionLeaseConflictParams{
		WorkspaceID: task.WorkspaceID, TaskID: task.ID, IssueID: task.IssueID,
		AgentID: task.AgentID, ChatSessionID: task.ChatSessionID,
	})
	if err != nil {
		return err
	}
	if conflict {
		return ErrLDAPExecutionStopPending
	}
	return nil
}

// restoreLDAPReceiptRun executes inside the native completion/failure
// transaction. No intermediate running state becomes visible to another caller.
func (s *TaskService) restoreLDAPReceiptRun(ctx context.Context, q *db.Queries, taskID pgtype.UUID) error {
	receipt, ok := executionlease.ReceiptFromContext(ctx)
	if !ok || !ldapauth.Only() {
		return nil
	}
	task, err := q.GetAgentTask(ctx, taskID)
	if err != nil {
		return err
	}
	task, err = q.SeeyonLockExecutionLeaseTask(ctx, db.SeeyonLockExecutionLeaseTaskParams{WorkspaceID: task.WorkspaceID, TaskID: taskID})
	if err != nil {
		return err
	}
	if task.RuntimeID != receipt.RuntimeID || !task.DispatchedAt.Valid || !task.DispatchedAt.Time.Equal(receipt.DispatchedAt) {
		return executionlease.ErrReceiptDispatch
	}
	if !receipt.StopConfirmed {
		if _, err := q.SeeyonLockReceiptAuthorization(ctx, db.SeeyonLockReceiptAuthorizationParams{
			WorkspaceID: task.WorkspaceID, TaskID: task.ID, AuthorizationEpoch: receipt.Epoch,
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ldapauth.ErrRevoked
			}
			return err
		}
	}
	if task.Status != "cancelled" || task.FailureReason.String != executionlease.FailureLeaseLapsed || task.LdapStopAckAt.Valid {
		return nil
	}
	_, err = q.SeeyonRestoreLeaseStoppedRun(ctx, db.SeeyonRestoreLeaseStoppedRunParams{
		WorkspaceID: task.WorkspaceID, TaskID: task.ID, RuntimeID: receipt.RuntimeID,
		DispatchedAt: task.DispatchedAt, AuthorizationEpoch: receipt.Epoch, AllowRevoked: receipt.StopConfirmed,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return executionlease.ErrReceiptDispatch
	}
	return err
}

func (s *TaskService) acknowledgeLDAPReceipt(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) error {
	receipt, ok := executionlease.ReceiptFromContext(ctx)
	if !ok || !ldapauth.Only() {
		return nil
	}
	if task.RuntimeID != receipt.RuntimeID || !task.DispatchedAt.Valid || !task.DispatchedAt.Time.Equal(receipt.DispatchedAt) {
		return executionlease.ErrReceiptDispatch
	}
	return q.SeeyonAcknowledgeExecutionStop(ctx, db.SeeyonAcknowledgeExecutionStopParams{
		WorkspaceID: task.WorkspaceID, TaskID: task.ID, RuntimeID: receipt.RuntimeID, DispatchedAt: task.DispatchedAt,
	})
}

func (s *TaskService) AcknowledgeLDAPStoppedTask(ctx context.Context, id pgtype.UUID) error {
	return s.runInTx(ctx, func(q *db.Queries) error {
		task, err := q.GetAgentTask(ctx, id)
		if err != nil {
			return err
		}
		return s.acknowledgeLDAPReceipt(ctx, q, task)
	})
}

// SettleLDAPLeaseStop accepts proof from the already-authenticated daemon. Its
// failure uses the existing authorization, retry budget, and session machinery.
func (s *TaskService) SettleLDAPLeaseStop(ctx context.Context, taskID pgtype.UUID, branch, durableDir, retiredSession, deliveryError string) (*db.AgentTaskQueue, error) {
	receipt, ok := executionlease.ReceiptFromContext(ctx)
	if !ok {
		return nil, errors.New("execution stop receipt identity is missing")
	}
	receipt.StopConfirmed = true
	ctx = executionlease.WithReceipt(ctx, receipt)
	reason, message := executionlease.FailureLeaseLapsed, "Execution stopped after losing connection to the server"
	if deliveryError != "" {
		// A preserved worktree needs human inspection before another run writes it.
		reason, message = "local_directory_error", message+": "+deliveryError
	}
	task, err := s.FailTask(ctx, taskID, message, "", "", branch, reason, false, retiredSession, durableDir)
	if err == nil && task != nil && task.Status == "cancelled" {
		// A user cancellation can win after the HTTP boundary read. Its reason
		// wins, but the genuine stop receipt must still release the barrier.
		err = s.AcknowledgeLDAPStoppedTask(ctx, taskID)
	}
	return task, err
}

func (s *TaskService) cancelLDAPRecoveryByUser(ctx context.Context, q *db.Queries, id pgtype.UUID, actor TaskCancellationActor) (db.AgentTaskQueue, bool, error) {
	if !ldapauth.Only() {
		return db.AgentTaskQueue{}, false, nil
	}
	task, err := q.GetAgentTask(ctx, id)
	if err != nil {
		return db.AgentTaskQueue{}, false, err
	}
	if task.Status != "cancelled" || task.FailureReason.String != executionlease.FailureLeaseLapsed {
		return db.AgentTaskQueue{}, false, nil
	}
	updated, err := q.SeeyonCancelLeaseRecoveryByUser(ctx, db.SeeyonCancelLeaseRecoveryByUserParams{
		WorkspaceID: task.WorkspaceID, TaskID: id, CancelledByType: pgtype.Text{String: actor.Type, Valid: true},
		CancelledByID: actor.ID, CancelledByName: pgtype.Text{String: actor.Name, Valid: actor.Name != ""},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return task, false, nil
	}
	return updated, err == nil, err
}
