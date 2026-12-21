package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	"github.com/multica-ai/multica/server/internal/seeyon/executionlease"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func writeExecutionReceiptError(w http.ResponseWriter, err error) bool {
	if errors.Is(err, ldapauth.ErrRevoked) {
		ldapError(w, ldapauth.ErrRevoked)
		return true
	}
	if errors.Is(err, executionlease.ErrReceiptDispatch) {
		writeError(w, http.StatusConflict, "execution receipt dispatch does not match")
		return true
	}
	return false
}

// A shared Agent runs on its publisher's machine. Only a dispatch-scoped
// receipt may use runtime ownership instead of membership in the receiver.
func (h *Handler) authorizeSharedExecutionReceipt(w http.ResponseWriter, r *http.Request, task db.AgentTaskQueue, joined *db.AgentRuntime) (bool, bool) {
	if !ldapauth.Only() || r.Header.Get(executionlease.ReceiptRuntimeHeader) == "" {
		return false, false
	}
	if joined == nil {
		runtime, err := h.Queries.GetAgentRuntime(r.Context(), task.RuntimeID)
		if err != nil {
			ldapError(w, ldapauth.VerificationReadError(err))
			return true, false
		}
		joined = &runtime
	}
	if !joined.WorkspaceID.Valid {
		ldapError(w, ldapauth.ErrRevoked)
		return true, false
	}
	if !daemonRuntimeBindingAllowed(r, joined.DaemonID, joined.OwnerID) {
		writeError(w, http.StatusNotFound, "task not found")
		return true, false
	}
	return true, h.validateExecutionReceipt(w, r, task)
}

func executionReceiptMessageTimes(ctx context.Context, messages []TaskMessageRequest, fallback []string, now time.Time) []string {
	receipt, ok := executionlease.ReceiptFromContext(ctx)
	if !ok || receipt.DispatchedAt.IsZero() {
		return fallback
	}
	start := receipt.DispatchedAt
	times := make([]string, len(messages))
	for i, msg := range messages {
		if msg.CreatedAt == nil || msg.CreatedAt.IsZero() || msg.CreatedAt.Before(start) || msg.CreatedAt.After(now.Add(maxTaskMessageClockSkew)) {
			return fallback
		}
		times[i] = msg.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	return times
}

// validateExecutionReceipt runs only after ordinary daemon ownership checks.
// Receipt metadata identifies a dispatch; it is not an authentication credential.
func (h *Handler) validateExecutionReceipt(w http.ResponseWriter, r *http.Request, task db.AgentTaskQueue) bool {
	if !ldapauth.Only() {
		return true
	}
	runtime, dispatch, epoch := r.Header.Get(executionlease.ReceiptRuntimeHeader), r.Header.Get(executionlease.ReceiptDispatchHeader), r.Header.Get(executionlease.ReceiptEpochHeader)
	if runtime == "" && dispatch == "" && epoch == "" {
		if control, ok := r.Context().Value(ldapControlKey{}).(ldapControlClaims); ok {
			id, err := util.ParseUUID(control.Epoch)
			if err != nil {
				ldapError(w, ldapauth.ErrRevoked)
				return false
			}
			*r = *r.WithContext(executionlease.WithReceipt(r.Context(), executionlease.Receipt{RuntimeID: task.RuntimeID, DispatchedAt: task.DispatchedAt.Time, Epoch: id}))
		}
		return true
	}
	suffix := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	stopReceipt := suffix == "cancel-ack" || suffix == "process-cleanup-confirmed"
	if r.Method != http.MethodPost || (suffix != "complete" && suffix != "fail" && !stopReceipt && suffix != "messages") {
		writeError(w, http.StatusBadRequest, "execution receipt is not valid for this operation")
		return false
	}
	runtimeID, err := util.ParseUUID(runtime)
	if err != nil || runtimeID != task.RuntimeID {
		writeError(w, http.StatusConflict, "execution receipt runtime does not match")
		return false
	}
	when, err := time.Parse(time.RFC3339Nano, dispatch)
	if err != nil || !task.DispatchedAt.Valid || !when.Equal(task.DispatchedAt.Time) {
		writeError(w, http.StatusConflict, "execution receipt dispatch does not match")
		return false
	}
	epochID, err := util.ParseUUID(epoch)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid execution receipt epoch")
		return false
	}
	control, signed := r.Context().Value(ldapControlKey{}).(ldapControlClaims)
	if signed && control.Epoch != epoch {
		ldapError(w, ldapauth.ErrRevoked)
		return false
	}
	// The middleware already verified this signature and exact dispatch. A
	// revoked execution can stop before its first renewal created a lease row.
	if stopReceipt && !signed {
		// A stopped originator may no longer be authorized. A valid daemon can
		// acknowledge its old dispatch, but this never grants permission to run.
		lease, lookupErr := h.Queries.SeeyonGetExecutionLease(r.Context(), db.SeeyonGetExecutionLeaseParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID})
		if lookupErr != nil && !errors.Is(lookupErr, pgx.ErrNoRows) {
			ldapError(w, ldapauth.ErrUnavailable)
			return false
		}
		if lookupErr == nil && lease.AuthorizationEpoch.Valid {
			if lease.AuthorizationEpoch != epochID || !lease.DispatchedAt.Time.Equal(when) || lease.RuntimeID != runtimeID {
				ldapError(w, ldapauth.ErrRevoked)
				return false
			}
		} else {
			binding, bindingErr := h.Queries.GetLDAPBinding(r.Context(), ldapauth.TaskOriginator(task))
			if bindingErr != nil {
				ldapError(w, ldapauth.VerificationReadError(bindingErr))
				return false
			}
			if binding.Epoch != epochID {
				ldapError(w, ldapauth.ErrRevoked)
				return false
			}
		}
	} else if !stopReceipt {
		binding, authErr := h.LDAP.AuthorizeTask(r.Context(), task)
		if authErr != nil {
			ldapError(w, authErr)
			return false
		}
		if binding.Epoch != epochID {
			ldapError(w, ldapauth.ErrRevoked)
			return false
		}
	}
	*r = *r.WithContext(executionlease.WithReceipt(r.Context(), executionlease.Receipt{RuntimeID: runtimeID, DispatchedAt: when, Epoch: epochID}))
	return true
}

func (h *Handler) settleLDAPExecutionStop(w http.ResponseWriter, r *http.Request, task db.AgentTaskQueue, req TaskCancelAckRequest) bool {
	if !ldapauth.Only() {
		return false
	}
	if _, ok := executionlease.ReceiptFromContext(r.Context()); !ok {
		return false
	}
	lapsed := req.FailureReason == ldapLeaseLapsedReason || task.FailureReason.String == executionlease.FailureLeaseLapsed
	canSettle := task.Status == "running" || task.Status == "dispatched" || task.Status == "waiting_local_directory" ||
		(task.Status == "cancelled" && task.FailureReason.String == executionlease.FailureLeaseLapsed && !task.LdapStopAckAt.Valid)
	if lapsed && canSettle {
		receipt, _ := executionlease.ReceiptFromContext(r.Context())
		receipt.StopConfirmed = true
		*r = *r.WithContext(executionlease.WithReceipt(r.Context(), receipt))
		settled, err := h.TaskService.SettleLDAPLeaseStop(r.Context(), task.ID, req.BranchName, req.DurableWorkDir, req.RetiredSessionID, req.ErrorMessage)
		if err != nil {
			if writeExecutionReceiptError(w, err) {
				return true
			}
			writeError(w, http.StatusServiceUnavailable, "failed to settle stopped execution")
			return true
		}
		if settled != nil && settled.Status == "cancelled" {
			return false // Preserve late branch/worktree delivery on the native ACK path.
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return true
	}
	// An ordinary stop still follows native cancellation; it never enters the
	// lease-retry allowlist, including a user cancel racing a lapsed receipt.
	message, reason := ldapStopSettlement(req.FailureReason)
	if _, err := h.TaskService.CancelTaskWithReason(r.Context(), task.ID, message, reason); err != nil {
		writeError(w, http.StatusServiceUnavailable, "failed to settle stopped execution")
		return true
	}
	return false
}
