package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// executionReceipt is a dispatch identity, not a credential. The authenticated
// server validates it against the task and this daemon before accepting replay.
type executionReceipt struct {
	TaskID    string `json:"task_id,omitempty"`
	RuntimeID string `json:"runtime_id,omitempty"`
	Dispatch  string `json:"dispatched_at,omitempty"`
	Epoch     string `json:"epoch,omitempty"`
}

type executionReceiptContextKey struct{}

func withExecutionReceipt(ctx context.Context, receipt executionReceipt) context.Context {
	if receipt.TaskID == "" || receipt.RuntimeID == "" || receipt.Dispatch == "" {
		return ctx
	}
	return context.WithValue(ctx, executionReceiptContextKey{}, receipt)
}

func applyExecutionReceipt(req *http.Request, daemonToken string) {
	r, ok := req.Context().Value(executionReceiptContextKey{}).(executionReceipt)
	if !ok {
		return
	}
	allowed := req.URL.Path == "/api/daemon/tasks/"+r.TaskID+"/complete" ||
		req.URL.Path == "/api/daemon/tasks/"+r.TaskID+"/fail" ||
		req.URL.Path == "/api/daemon/tasks/"+r.TaskID+"/cancel-ack" ||
		req.URL.Path == "/api/daemon/tasks/"+r.TaskID+"/process-cleanup-confirmed" ||
		req.URL.Path == "/api/daemon/tasks/"+r.TaskID+"/messages"
	if !allowed {
		return
	}
	// Live work retains its task-bound originator authorization even when the
	// person who enrolled the shared runtime is no longer eligible. After a
	// restart the control is absent, so replay uses the current daemon PAT.
	if !strings.HasPrefix(req.Header.Get("Authorization"), "Bearer mlc_") {
		req.Header.Set("Authorization", "Bearer "+daemonToken)
	}
	req.Header.Set("X-Multica-Receipt-Runtime", r.RuntimeID)
	req.Header.Set("X-Multica-Receipt-Dispatch", r.Dispatch)
	if r.Epoch != "" {
		req.Header.Set("X-Multica-Receipt-Epoch", r.Epoch)
	}
}

func applyLeaseStopReason(ack *TaskCancelAck, reason *leaseStopReason) {
	if reason == nil {
		return
	}
	// Keep delivery failures as an additional error; the primary interruption
	// reason controls whether the server may safely recover the execution.
	switch *reason {
	case leaseStopLapsed:
		ack.FailureReason = daemonLeaseLapsedReason
	case leaseStopRejected:
		ack.FailureReason = daemonLeaseRejectedReason
	}
}

func (d *Daemon) reportTaskCancelled(ctx context.Context, taskID string, ack TaskCancelAck) error {
	return d.reportTerminalTask(ctx, terminalTaskReport{
		kind: terminalTaskReportCancelAck, taskID: taskID,
		branchName: ack.BranchName, durableWorkDir: ack.DurableWorkDir,
		errorMessage: ack.ErrorMessage, failureReason: ack.FailureReason,
		retiredSessionID:        ack.RetiredSessionID,
		processCleanupConfirmed: ack.ProcessCleanupConfirmed,
		processCleanupCheck:     ack.ProcessCleanupCheck,
	})
}

// Recovery must not declare a finished execution lost before its durable result
// has reached the server. A corrupt or quarantined record also requires explicit
// operator resolution; it is not permission to run the work again.
func (d *Daemon) recoverOrphansAfterReports(ctx context.Context, runtimeID string) error {
	if _, blocked := d.orphanRecovery.LoadOrStore(runtimeID, struct{}{}); !blocked {
		d.signalTerminalReportReplay()
	}
	d.orphanRecoveryMu.Lock()
	defer d.orphanRecoveryMu.Unlock()
	if !d.trySetClaimBarrier() {
		return errors.New("orphan recovery deferred until active work and claims drain")
	}
	defer d.releaseClaimBarrier()
	pending, _ := d.replayPendingTerminalReports(ctx)
	if pending > 0 {
		return errors.New("orphan recovery blocked by undelivered terminal reports")
	}
	if d.terminalReports != nil {
		stats, err := d.terminalReports.stats()
		if err != nil {
			return fmt.Errorf("orphan recovery blocked: inspect terminal reports: %w", err)
		}
		if stats.PendingCount+stats.FailedCount > 0 {
			return errors.New("orphan recovery blocked by pending or quarantined terminal reports")
		}
	}
	// History alone is not a completed outcome. Retain and diagnose denied
	// batches, but do not let them strand unrelated runtimes forever. Any
	// completed/failed result still waiting for its history is protected by
	// the terminal queue check above.
	if err := d.flushMessageReportsForTask(ctx, ""); err != nil {
		d.logger.Warn("execution history remains queued while recovering lost executions", "runtime_id", runtimeID, "error", err)
	}
	if err := d.client.RecoverOrphans(ctx, runtimeID); err != nil {
		return err
	}
	d.orphanRecovery.Delete(runtimeID)
	return nil
}

func (d *Daemon) claimableRuntimeIDs() []string {
	ids := d.allRuntimeIDs()
	ready := ids[:0]
	for _, id := range ids {
		if _, blocked := d.orphanRecovery.Load(id); !blocked {
			ready = append(ready, id)
		}
	}
	return ready
}

func (d *Daemon) retryOrphanRecoveries(ctx context.Context) bool {
	remaining := false
	d.orphanRecovery.Range(func(key, _ any) bool {
		if err := d.recoverOrphansAfterReports(ctx, key.(string)); err != nil {
			remaining = true
			d.logger.Warn("orphan recovery remains blocked", "runtime_id", key, "error", err)
			return false
		}
		return ctx.Err() == nil
	})
	return remaining
}

// executionLeaseStoppedError carries a preparation watcher's explicit decision
// to the outer task owner, which is responsible for durable stop settlement.
type executionLeaseStoppedError struct {
	reason leaseStopReason
	cause  error
}

func (e *executionLeaseStoppedError) Error() string {
	return fmt.Sprintf("execution lease stopped during preparation (%s): %v", e.reason, e.cause)
}
func (e *executionLeaseStoppedError) Unwrap() error { return e.cause }
