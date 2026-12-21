package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func recoveryTestDaemon(t *testing.T, serverURL string) *Daemon {
	t.Helper()
	return New(Config{ServerBaseURL: serverURL, WorkspacesRoot: t.TempDir(), DaemonID: "recovery-test"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestLDAPCancelAcknowledgementDurableAcrossOutageAndRestart(t *testing.T) {
	defer noSleepRetry(t)()
	var online atomic.Bool
	var calls atomic.Int32
	receipt := executionReceipt{TaskID: "task-stop", RuntimeID: "runtime-stop", Dispatch: "2026-11-07T06:43:07Z", Epoch: "epoch-stop"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/daemon/tasks/task-stop/cancel-ack" {
			t.Errorf("path = %s", r.URL.Path)
		}
		wantAuth := "Bearer mlc_must_not_be_persisted"
		if online.Load() {
			wantAuth = "Bearer daemon-current"
		}
		if r.Header.Get("Authorization") != wantAuth || r.Header.Get("X-Multica-Receipt-Runtime") != receipt.RuntimeID || r.Header.Get("X-Multica-Receipt-Dispatch") != receipt.Dispatch || r.Header.Get("X-Multica-Receipt-Epoch") != receipt.Epoch {
			t.Errorf("receipt dispatch/authentication missing")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["process_cleanup_confirmed"] != true || body["failure_reason"] != daemonLeaseLapsedReason || body["branch_name"] != "agent/preserved" || body["durable_work_dir"] != "/project" || body["error_message"] != "preserved work" {
			t.Errorf("stop receipt payload changed: %v", body)
		}
		if !online.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	d := recoveryTestDaemon(t, srv.URL)
	d.client.SetToken("daemon-current")
	d.client.taskReceipts.Store(receipt.TaskID, receipt)
	d.client.executionControls.Store(receipt.TaskID, executionControl{Token: "mlc_must_not_be_persisted", Epoch: receipt.Epoch})
	confirmed := true
	ack := TaskCancelAck{ProcessCleanupConfirmed: &confirmed, FailureReason: daemonLeaseLapsedReason, BranchName: "agent/preserved", DurableWorkDir: "/project", ErrorMessage: "preserved work"}
	if err := d.reportTaskCancelled(context.Background(), receipt.TaskID, ack); err == nil {
		t.Fatal("outage unexpectedly accepted receipt")
	}
	if calls.Load() != int32(len(defaultTerminalRetrySchedule)+1) {
		t.Fatalf("attempts = %d", calls.Load())
	}
	items, err := d.terminalReports.list()
	if err != nil || len(items) != 1 {
		t.Fatalf("pending = %v / %v", items, err)
	}
	if items[0].report.failureReason != daemonLeaseLapsedReason || items[0].report.receipt != receipt || items[0].report.branchName != ack.BranchName {
		t.Fatalf("lost stop payload: %+v", items[0].report)
	}
	body, err := os.ReadFile(filepath.Join(d.terminalReports.dir, items[0].fileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "mlc_") || strings.Contains(string(body), "daemon-current") {
		t.Fatal("credential persisted in outbox")
	}
	restarted := New(d.cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	restarted.client.SetToken("daemon-current")
	online.Store(true)
	if pending, delivered := restarted.replayPendingTerminalReports(context.Background()); pending != 0 || delivered != 1 {
		t.Fatalf("restart replay = %d/%d", pending, delivered)
	}
}

func TestLDAPCancelReplayPreservesPendingCleanupCheck(t *testing.T) {
	defer noSleepRetry(t)()
	var online atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !online.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["process_cleanup_confirmed"] != false || body["process_cleanup_check"] != true || body["failure_reason"] != "cleanup_unconfirmed" {
			t.Errorf("replay lost the outstanding cleanup check: %v", body)
		}
	}))
	defer srv.Close()
	d := recoveryTestDaemon(t, srv.URL)
	ack := taskCancelAcknowledgement(TaskResult{
		Status: "blocked", FailureReason: "cleanup_unconfirmed", ProcessCleanupCheck: true,
	}, nil, "pi")
	if err := d.reportTaskCancelled(t.Context(), "task-check", ack); err == nil {
		t.Fatal("outage unexpectedly accepted receipt")
	}
	online.Store(true)
	restarted := New(d.cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if pending, delivered := restarted.replayPendingTerminalReports(t.Context()); pending != 0 || delivered != 1 {
		t.Fatalf("restart replay = %d/%d", pending, delivered)
	}
}

func TestLDAPProcessCleanupReplayKeepsDispatchIdentity(t *testing.T) {
	task := cleanupTask("task-cleanup")
	task.DispatchedAt, task.ExecutionEpoch = "2026-12-17T12:00:00Z", "epoch-cleanup"
	task.ExecutionControlToken = "mlc_do_not_persist"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer cleanup-daemon" || r.Header.Get("X-Multica-Receipt-Runtime") != task.RuntimeID ||
			r.Header.Get("X-Multica-Receipt-Dispatch") != task.DispatchedAt || r.Header.Get("X-Multica-Receipt-Epoch") != task.ExecutionEpoch {
			t.Error("missing daemon identity or wrong dispatch after restart")
		}
		_, _ = w.Write([]byte(`{"confirmed":true}`))
	}))
	defer srv.Close()
	first := recoveryTestDaemon(t, srv.URL)
	ctx, cancel := context.WithCancel(t.Context())
	first.processCleanups.exited = (&fakeExitCheck{}).check
	first.processCleanups.start(ctx)
	first.processCleanups.arm(task, evidenceWith(residualProcess), slog.Default())
	cancel()
	waitWatchEnded(t, first.processCleanups, task.ID)
	data, err := os.ReadFile(filepath.Join(first.processCleanups.dir, processCleanupFileName(task.ID)))
	if err != nil || strings.Contains(string(data), "mlc_") {
		t.Fatal("cleanup check not persisted safely")
	}

	restarted := New(first.cfg, first.logger)
	restarted.client.SetToken("cleanup-daemon")
	restarted.client.executionControls.Store(task.ID, executionControl{Token: "mlc_other_delivery"})
	exits := &fakeExitCheck{}
	exits.exited.Store(true)
	restarted.processCleanups.exited = exits.check
	restarted.processCleanups.start(t.Context())
	waitWatchEnded(t, restarted.processCleanups, task.ID)
	if calls.Load() != 1 {
		t.Fatalf("cleanup reports = %d", calls.Load())
	}
}

func TestLDAPLeaseStopReasonPreservesDeliveryError(t *testing.T) {
	for _, tc := range []struct {
		reason leaseStopReason
		want   string
	}{{leaseStopLapsed, daemonLeaseLapsedReason}, {leaseStopRejected, daemonLeaseRejectedReason}} {
		ack := TaskCancelAck{ErrorMessage: "worktree preserved", FailureReason: "local_directory_error"}
		applyLeaseStopReason(&ack, &tc.reason)
		if ack.FailureReason != tc.want || ack.ErrorMessage != "worktree preserved" {
			t.Fatalf("stop attribution = %+v", ack)
		}
	}
}

func TestLDAPStartupReplaysFinishedResultBeforeRecoveringOrphans(t *testing.T) {
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		order = append(order, "recover")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	d := recoveryTestDaemon(t, srv.URL)
	if err := d.terminalReports.enqueue(terminalTaskReport{kind: terminalTaskReportComplete, taskID: "finished", output: "final work"}); err != nil {
		t.Fatal(err)
	}
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		order = append(order, "complete")
		return nil
	}
	if err := d.recoverOrphansAfterReports(context.Background(), "runtime"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "complete,recover" {
		t.Fatalf("startup order = %v", order)
	}
}

func TestLDAPStartupPendingResultBlocksRecoveryAndClaimsUntilDelivered(t *testing.T) {
	var recoverCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { recoverCalls.Add(1); w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	d := recoveryTestDaemon(t, srv.URL)
	d.workspaces["workspace"] = &workspaceState{runtimeIDs: []string{"runtime", "independent"}}
	if err := d.terminalReports.enqueue(terminalTaskReport{kind: terminalTaskReportComplete, taskID: "finished", output: "answer"}); err != nil {
		t.Fatal(err)
	}
	d.terminalReportSend = func(context.Context, terminalTaskReport, []time.Duration) error { return errors.New("network down") }
	if err := d.recoverOrphansAfterReports(context.Background(), "runtime"); err == nil {
		t.Fatal("pending completion did not block recovery")
	}
	if recoverCalls.Load() != 0 {
		t.Fatal("orphan recovery ran before result delivery")
	}
	if len(d.terminalReportWakeup) == 0 {
		t.Fatal("blocked recovery did not wake the background retry loop")
	}
	ids := d.claimableRuntimeIDs()
	if len(ids) != 1 || ids[0] != "independent" {
		t.Fatalf("claimable runtimes = %v", ids)
	}
	d.terminalReportSend = func(context.Context, terminalTaskReport, []time.Duration) error { return nil }
	if pending := d.retryOrphanRecoveries(context.Background()); pending {
		t.Fatal("recovery remained blocked after delivery")
	}
	if recoverCalls.Load() != 1 || len(d.claimableRuntimeIDs()) != 2 {
		t.Fatalf("recovery not completed: calls %d", recoverCalls.Load())
	}
}

func TestLDAPStartupUnreadableQueueAndActiveTaskDoNotRecover(t *testing.T) {
	for _, state := range []string{"corrupt", "active", "claim"} {
		t.Run(state, func(t *testing.T) {
			d := recoveryTestDaemon(t, "http://127.0.0.1:1")
			if state == "corrupt" {
				if err := d.terminalReports.ensureDir(); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(d.terminalReports.dir, "unknown.json"), []byte("broken"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else if state == "active" {
				d.activeTasks.Add(1)
			} else {
				d.claimsInFlight = 1
			}
			if err := d.recoverOrphansAfterReports(context.Background(), "runtime"); err == nil {
				t.Fatal("unsafe orphan recovery permitted")
			}
			if _, blocked := d.orphanRecovery.Load("runtime"); !blocked {
				t.Fatal("recovery barrier missing")
			}
		})
	}
}

func TestLDAPReceiptCannotLeakOntoAnotherTaskOrControlEndpoint(t *testing.T) {
	r := executionReceipt{TaskID: "a", RuntimeID: "rt", Dispatch: "dispatch", Epoch: "epoch"}
	for _, path := range []string{"/api/daemon/tasks/b/complete", "/api/daemon/tasks/a/authorization", "/api/daemon/runtimes/rt/recover-orphans"} {
		req, err := http.NewRequestWithContext(withExecutionReceipt(context.Background(), r), http.MethodPost, "http://test"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer unchanged")
		applyExecutionReceipt(req, "daemon")
		if req.Header.Get("Authorization") != "Bearer unchanged" || req.Header.Get("X-Multica-Receipt-Runtime") != "" {
			t.Fatalf("receipt leaked to %s", path)
		}
	}
}

func TestLDAPMessagesSurviveOutageAndPrecedeTerminalResult(t *testing.T) {
	var online bool
	var order []string
	d := recoveryTestDaemon(t, "http://test")
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		if !online {
			return errors.New("offline")
		}
		if r.kind == terminalTaskReportMessages {
			var msgs []TaskMessageData
			if err := json.Unmarshal([]byte(r.output), &msgs); err != nil {
				t.Fatal(err)
			}
			if len(msgs) != 1 || msgs[0].Seq != 7 || !msgs[0].CreatedAt.Equal(time.Date(2026, 11, 7, 6, 46, 31, 0, time.UTC)) {
				t.Fatalf("message changed: %v", msgs)
			}
			order = append(order, "messages")
		} else {
			order = append(order, "complete")
		}
		return nil
	}
	messages := []TaskMessageData{{Seq: 7, Type: "text", Content: "not lost", CreatedAt: time.Date(2026, 11, 7, 6, 46, 31, 0, time.UTC)}}
	if _, err := d.reportTaskMessages(context.Background(), "task", messages, 0); err == nil {
		t.Fatal("outage accepted messages")
	}
	if items, err := d.messageReports.list(); err != nil || len(items) != 1 {
		t.Fatalf("message outbox = %v, %v", items, err)
	}
	online = true
	if err := d.reportTerminalTask(context.Background(), terminalTaskReport{kind: terminalTaskReportComplete, taskID: "task", output: "done"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "messages,complete" {
		t.Fatalf("order = %v", order)
	}
	if items, err := d.messageReports.list(); err != nil || len(items) != 0 {
		t.Fatalf("delivered message retained = %v, %v", items, err)
	}
}

func TestLDAPMessageOutboxCapacityIsBoundedAndReportsFailure(t *testing.T) {
	d := recoveryTestDaemon(t, "http://test")
	d.messageReports.maxBytes = 1
	d.terminalReportSend = func(context.Context, terminalTaskReport, []time.Duration) error { return errors.New("offline") }
	_, err := d.reportTaskMessages(context.Background(), "task", []TaskMessageData{{Seq: 1, Type: "text", Content: "message"}}, 0)
	if err == nil || !strings.Contains(err.Error(), "capacity exceeded") {
		t.Fatalf("capacity not visible: %v", err)
	}
	if items, err := d.messageReports.list(); err != nil || len(items) != 0 {
		t.Fatalf("capacity exceeded: %v, %v", items, err)
	}
}

func TestLDAPConflictingStopDoesNotOverwritePendingSuccess(t *testing.T) {
	d := recoveryTestDaemon(t, "http://test")
	if err := d.terminalReports.enqueue(terminalTaskReport{kind: terminalTaskReportComplete, taskID: "task", output: "successful output"}); err != nil {
		t.Fatal(err)
	}
	var sent bool
	d.terminalReportSend = func(context.Context, terminalTaskReport, []time.Duration) error { sent = true; return nil }
	if err := d.reportTaskCancelled(context.Background(), "task", TaskCancelAck{FailureReason: daemonLeaseLapsedReason}); !errors.Is(err, errTerminalReportConflict) {
		t.Fatalf("conflict = %v", err)
	}
	if sent {
		t.Fatal("conflicting stop was sent ahead of durable success")
	}
	items, err := d.terminalReports.list()
	if err != nil || len(items) != 1 || items[0].report.output != "successful output" {
		t.Fatalf("original result lost: %v/%v", items, err)
	}
}

func TestLDAPStopAcknowledgementDoesNotWaitForRejectedHistory(t *testing.T) {
	d := recoveryTestDaemon(t, "http://test")
	body, err := json.Marshal([]TaskMessageData{{Seq: 1, Type: "text", Content: "retained"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.messageReports.enqueue(terminalTaskReport{kind: terminalTaskReportMessages, taskID: "task", output: string(body)}); err != nil {
		t.Fatal(err)
	}
	var stopped bool
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		if r.kind == terminalTaskReportMessages {
			return &requestError{StatusCode: http.StatusForbidden, Body: "revoked"}
		}
		if r.kind != terminalTaskReportCancelAck {
			t.Fatalf("unexpected report kind %d", r.kind)
		}
		stopped = true
		return nil
	}
	if err := d.reportTaskCancelled(context.Background(), "task", TaskCancelAck{FailureReason: daemonLeaseRejectedReason}); err != nil {
		t.Fatal(err)
	}
	if !stopped {
		t.Fatal("stop acknowledgement blocked by history")
	}
	if items, err := d.messageReports.list(); err != nil || len(items) != 1 {
		t.Fatalf("retained history lost: %v / %v", items, err)
	}
}

func TestLDAPHistoryRejectionDoesNotQuarantineUnsentSuccess(t *testing.T) {
	d := recoveryTestDaemon(t, "http://test")
	body, err := json.Marshal([]TaskMessageData{{Seq: 1, Type: "text", Content: "retained"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.messageReports.enqueue(terminalTaskReport{kind: terminalTaskReportMessages, taskID: "task", output: string(body)}); err != nil {
		t.Fatal(err)
	}
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		if r.kind != terminalTaskReportMessages {
			t.Fatal("terminal report sent before history")
		}
		return &requestError{StatusCode: http.StatusForbidden, Body: "revoked"}
	}
	now := time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)
	d.terminalReportNow = func() time.Time { return now }
	if err := d.reportTerminalTask(context.Background(), terminalTaskReport{kind: terminalTaskReportComplete, taskID: "task", output: "success"}); err == nil {
		t.Fatal("expected history barrier")
	}
	for range 4 {
		now = now.Add(11 * time.Minute)
		d.replayPendingTerminalReports(context.Background())
	}
	stats, err := d.terminalReports.stats()
	if err != nil || stats.PendingCount != 1 || stats.FailedCount != 0 {
		t.Fatalf("unsent success incorrectly quarantined: %+v / %v", stats, err)
	}
}

func TestLDAPUnrelatedCorruptHistoryDoesNotBlockCompletedOutcome(t *testing.T) {
	d := recoveryTestDaemon(t, "http://test")
	if err := d.messageReports.ensureDir(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.messageReports.dir, "corrupt.json"), []byte("broken history"), 0600); err != nil {
		t.Fatal(err)
	}
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		if r.kind != terminalTaskReportComplete || r.taskID != "unrelated-task" {
			t.Fatal("unexpected report")
		}
		return nil
	}
	if err := d.reportTerminalTask(context.Background(), terminalTaskReport{kind: terminalTaskReportComplete, taskID: "unrelated-task", output: "done"}); err != nil {
		t.Fatalf("unrelated history blocked a completed outcome: %v", err)
	}
	if _, err := os.Stat(filepath.Join(d.messageReports.dir, "corrupt.json")); err != nil {
		t.Fatal("corrupt evidence was removed")
	}
}

func TestLDAPPermanentlyRejectedHistoryDoesNotStarveOtherTasks(t *testing.T) {
	d := recoveryTestDaemon(t, "http://test")
	for _, id := range []string{"a", "b"} {
		if err := d.messageReports.enqueue(terminalTaskReport{kind: terminalTaskReportMessages, taskID: id, output: `[{"seq":1,"type":"text","content":"kept"}]`}); err != nil {
			t.Fatal(err)
		}
	}
	items, err := d.messageReports.list()
	if err != nil || len(items) != 2 {
		t.Fatal("missing messages")
	}
	rejected := items[0].report.taskID
	var delivered bool
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		if r.taskID == rejected {
			return &requestError{StatusCode: 403, Body: "revoked"}
		}
		delivered = true
		return nil
	}
	_ = d.flushMessageReportsForTask(context.Background(), "")
	if !delivered {
		t.Fatal("rejected history starved another task's history")
	}
}

func TestLDAPRejectedHistoryCannotOccupyEveryBoundedReplayPass(t *testing.T) {
	d := recoveryTestDaemon(t, "http://test")
	for i := range 40 {
		if err := d.messageReports.enqueue(terminalTaskReport{kind: terminalTaskReportMessages, taskID: fmt.Sprint(i), output: `[{"seq":1,"type":"text"}]`}); err != nil {
			t.Fatal(err)
		}
	}
	items, err := d.messageReports.list()
	if err != nil {
		t.Fatal(err)
	}
	blocked := map[string]bool{}
	for _, item := range items[:32] {
		blocked[item.report.taskID] = true
	}
	delivered := 0
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		if blocked[r.taskID] {
			return &requestError{StatusCode: 403, Body: "revoked"}
		}
		delivered++
		return nil
	}
	for range 2 {
		_ = d.flushMessageReportsForTask(context.Background(), "")
	}
	if delivered != 8 {
		t.Fatalf("healthy history delivered=%d want=8", delivered)
	}
}

func TestLDAPLateResultUsesItsCapturedDispatchInsteadOfNewMapEntry(t *testing.T) {
	d := recoveryTestDaemon(t, "http://test")
	old := executionReceipt{TaskID: "task", RuntimeID: "runtime", Dispatch: "old-dispatch", Epoch: "epoch"}
	newer := old
	newer.Dispatch = "new-dispatch"
	d.client.taskReceipts.Store("task", newer)
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		if r.receipt != old {
			t.Fatalf("late result retargeted to new dispatch: %+v", r.receipt)
		}
		return nil
	}
	ctx := withExecutionReceipt(context.Background(), old)
	if err := d.reportTerminalTask(ctx, terminalTaskReport{kind: terminalTaskReportComplete, taskID: "task", output: "old result"}); err != nil {
		t.Fatal(err)
	}
}

func TestLDAPMessageReplayCarriesStableDispatchIdempotencyKey(t *testing.T) {
	d := recoveryTestDaemon(t, "http://test")
	receipt := executionReceipt{TaskID: "task", RuntimeID: "runtime", Dispatch: "2026-11-07T06:46:25Z", Epoch: "epoch"}
	ctx := withExecutionReceipt(context.Background(), receipt)
	messages := []TaskMessageData{{Seq: 3, Type: "text", Content: "once", CreatedAt: time.Now().UTC()}}
	var keys []string
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		var ms []TaskMessageData
		if err := json.Unmarshal([]byte(r.output), &ms); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, ms[0].IdempotencyKey)
		return errors.New("response lost after commit")
	}
	if _, err := d.reportTaskMessages(ctx, "task", messages, 0); err == nil {
		t.Fatal("expected response loss")
	}
	if err := d.flushMessageReportsForTask(ctx, "task"); err == nil {
		t.Fatal("expected response loss")
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] || !strings.Contains(keys[0], receipt.Dispatch) {
		t.Fatalf("unstable replay key: %v", keys)
	}
	if messages[0].IdempotencyKey != "" {
		t.Fatal("caller slice mutated")
	}
}

func TestLDAPLiveReceiptRetainsOriginatorControlWhenEnrollerTokenRejected(t *testing.T) {
	for _, kind := range []terminalTaskReportKind{terminalTaskReportComplete, terminalTaskReportFail, terminalTaskReportCancelAck, terminalTaskReportMessages} {
		t.Run(terminalReportKindLabel(kind), func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer mlc_valid_originator" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if r.Header.Get("X-Multica-Receipt-Dispatch") != "dispatch" {
					t.Error("dispatch fence missing")
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			d := recoveryTestDaemon(t, srv.URL)
			d.client.SetToken("revoked_enrolling_owner_PAT")
			d.client.executionControls.Store("task", executionControl{Token: "mlc_valid_originator", Epoch: "epoch"})
			report := terminalTaskReport{kind: kind, taskID: "task", receipt: executionReceipt{TaskID: "task", RuntimeID: "runtime", Dispatch: "dispatch", Epoch: "epoch"}}
			if kind == terminalTaskReportMessages {
				report.output = `[{"seq":1,"type":"text","content":"live"}]`
			}
			if err := d.sendTerminalTaskReport(context.Background(), report, nil); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatalf("attempts=%d", calls.Load())
			}
		})
	}
}

func terminalReportKindLabel(kind terminalTaskReportKind) string {
	s, err := terminalReportKindName(kind)
	if err != nil {
		return "invalid"
	}
	return s
}

func TestLDAPDeniedOldHistoryDoesNotBlockUnrelatedRuntimeRecovery(t *testing.T) {
	var recoverCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { recoverCalls.Add(1); w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	d := recoveryTestDaemon(t, srv.URL)
	body, err := json.Marshal([]TaskMessageData{{Seq: 1, Type: "text", Content: "retained old history"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.messageReports.enqueue(terminalTaskReport{kind: terminalTaskReportMessages, taskID: "old-task", output: string(body)}); err != nil {
		t.Fatal(err)
	}
	d.terminalReportSend = func(context.Context, terminalTaskReport, []time.Duration) error {
		return &requestError{StatusCode: http.StatusUnauthorized, Body: "old account no longer authorized"}
	}
	if err := d.recoverOrphansAfterReports(context.Background(), "unrelated-runtime"); err != nil {
		t.Fatal(err)
	}
	if recoverCalls.Load() != 1 {
		t.Fatal("old history blocked unrelated runtime")
	}
	if items, err := d.messageReports.list(); err != nil || len(items) != 1 {
		t.Fatalf("denied history not preserved: %v/%v", items, err)
	}
	if err := d.terminalReports.enqueue(terminalTaskReport{kind: terminalTaskReportComplete, taskID: "old-task", output: "finished result"}); err != nil {
		t.Fatal(err)
	}
	if err := d.recoverOrphansAfterReports(context.Background(), "original-runtime"); err == nil {
		t.Fatal("unresolved successful outcome allowed orphan recovery")
	}
	if recoverCalls.Load() != 1 {
		t.Fatal("completed outcome was not protected")
	}
}

func TestLDAPDirectoryWaitLeaseLapsePersistsStopAcknowledgement(t *testing.T) {
	defer noSleepRetry(t)()
	oldGrace := executionLeaseGrace
	executionLeaseGrace = 5 * time.Millisecond
	t.Cleanup(func() { executionLeaseGrace = oldGrace })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/wait-local-directory"), strings.HasSuffix(r.URL.Path, "/prepare-lease"):
			w.WriteHeader(http.StatusOK)
		case strings.HasSuffix(r.URL.Path, "/authorization"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task_id":"waiter","epoch":"epoch","ttl_ms":500}`))
		default:
			t.Errorf("unexpected waiter request: %s", r.URL.Path)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	d := recoveryTestDaemon(t, srv.URL)
	d.cfg.DaemonID = "fixture-daemon"
	d.localPathLocks = NewLocalPathLocker()
	path := t.TempDir()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	release, err := d.localPathLocks.Acquire(context.Background(), real, "holder", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ref, err := json.Marshal(localDirectoryRef{LocalPath: path, DaemonID: d.cfg.DaemonID, ExecutionMode: "in_place"})
	if err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "waiter", RuntimeID: "runtime", DispatchedAt: "2026-11-07T06:46:25Z", ExecutionEpoch: "epoch", ProjectResources: []ProjectResourceData{{ID: "resource", ResourceType: localDirectoryResourceType, ResourceRef: ref}}}
	d.client.executionControls.Store(task.ID, executionControl{Token: "mlc_waiter", Epoch: task.ExecutionEpoch})
	d.client.taskReceipts.Store(task.ID, executionReceipt{TaskID: task.ID, RuntimeID: task.RuntimeID, Dispatch: task.DispatchedAt, Epoch: task.ExecutionEpoch})
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		if r.kind != terminalTaskReportCancelAck || r.failureReason != daemonLeaseLapsedReason {
			t.Fatalf("wait stop report = %+v", r)
		}
		return &requestError{StatusCode: http.StatusBadGateway, Body: "offline"}
	}
	got, abort := d.acquireLocalDirectoryLockIfNeeded(context.Background(), task, slog.New(slog.NewTextHandler(io.Discard, nil)), newTestTaskSlot(0))
	if !abort || got != nil {
		t.Fatal("lease-lapsed directory waiter did not abort")
	}
	items, err := d.terminalReports.list()
	if err != nil || len(items) != 1 || items[0].report.kind != terminalTaskReportCancelAck || items[0].report.failureReason != daemonLeaseLapsedReason {
		t.Fatalf("waiter stop was not durable: %+v / %v", items, err)
	}
}

func TestLDAPPreparationWatcherStopIsSettledAsDurableAcknowledgement(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/authorization") {
			t.Errorf("unexpected preparation request %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"task_id":"prepare-stop","epoch":"epoch","ttl_ms":15000}`))
	}))
	defer srv.Close()
	d := recoveryTestDaemon(t, srv.URL)
	d.runtimeIndex["runtime"] = Runtime{ID: "runtime", Provider: "claude"}
	d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
		return TaskResult{}, &executionLeaseStoppedError{reason: leaseStopLapsed, cause: context.Canceled}
	})
	var got terminalTaskReport
	d.terminalReportSend = func(_ context.Context, r terminalTaskReport, _ []time.Duration) error {
		got = r
		return errors.New("receipt temporarily offline")
	}
	defer noSleepRetry(t)()
	d.handleTask(context.Background(), Task{ID: "prepare-stop", RuntimeID: "runtime", WorkspaceID: "workspace", IssueID: "issue", ExecutionControlToken: "mlc_prepare", ExecutionEpoch: "epoch", DispatchedAt: "2026-11-07T06:46:25Z"}, newTestTaskSlot(0))
	if got.kind != terminalTaskReportCancelAck || got.failureReason != daemonLeaseLapsedReason {
		t.Fatalf("prepare interruption became wrong terminal report: %+v", got)
	}
	items, err := d.terminalReports.list()
	if err != nil || len(items) != 1 {
		t.Fatalf("prepare ACK not durable: %+v / %v", items, err)
	}
}

func TestLDAPDuplicateDeliveryCannotReplaceActiveControl(t *testing.T) {
	d := recoveryTestDaemon(t, "http://localhost")
	task := Task{ID: "task", RuntimeID: "rt", DispatchedAt: "new", ExecutionControlToken: "mlc_new", ExecutionEpoch: "new", InitiatorName: "Alice", IssueID: "issue"}
	previous := executionReceipt{TaskID: task.ID, RuntimeID: task.RuntimeID, Dispatch: "old", Epoch: "old"}
	d.client.taskReceipts.Store(task.ID, previous)
	d.client.executionControls.Store(task.ID, executionControl{Token: "mlc_old", Epoch: "old"})
	d.handleTask(t.Context(), task, newTestTaskSlot(0))
	if receipt, ok := d.client.taskReceipts.Load(task.ID); !ok || receipt != previous {
		t.Fatal("duplicate replaced the active dispatch receipt")
	}
	if d.client.controlForPath("/api/daemon/tasks/task/status", "daemon") != "mlc_old" {
		t.Fatal("duplicate replaced or erased the active lease")
	}
	prompt := BuildPrompt(task, "codex")
	if !strings.Contains(prompt, "originator’s authorization") || strings.Contains(prompt, "remain scoped to the runtime owner") || strings.Contains(prompt, task.ExecutionControlToken) {
		t.Fatal("task identity guidance does not match the LDAP authorization boundary")
	}
}

// The live ticker and the durable replayer must never both own a failed flush.
func TestLDAPAdaptiveFlushPersistsOnceAndReplaysAfterRestart(t *testing.T) {
	var online atomic.Bool
	stub, server := newBatchServer(t, func(n int, w http.ResponseWriter) {
		if n == 0 {
			answerInterval(1700)(n, w)
			return
		}
		if !online.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		answerInterval(5000)(n, w)
	})
	d := recoveryTestDaemon(t, stub.client.baseURL)
	id := "task-" + t.Name()
	receipt := executionReceipt{TaskID: id, RuntimeID: "runtime", Dispatch: "2026-11-07T06:46:25Z", Epoch: "epoch"}
	d.client.taskReceipts.Store(id, receipt)

	// Wait for the first response before generating the second batch. The
	// drain reports a large frame immediately even with the longer interval.
	release := make(chan struct{})
	close(release)
	runDrain(t, d, largeFrameBackend{reported: server.arrived, sent: make(chan struct{}), release: release})
	live := server.snapshot()
	if len(live) < 2 || live[0].FlushIntervalMs != taskMessageFlushInterval.Milliseconds() {
		t.Fatalf("live batches: %d", len(live))
	}
	keys := map[string]bool{}
	for _, batch := range live[1:] {
		if batch.FlushIntervalMs != 1700 {
			t.Fatalf("lost server interval: %d", batch.FlushIntervalMs)
		}
		for _, m := range batch.Messages {
			if keys[m.IdempotencyKey] || !strings.Contains(m.IdempotencyKey, receipt.Dispatch) {
				t.Fatalf("duplicate or unfenced message: %q", m.IdempotencyKey)
			}
			keys[m.IdempotencyKey] = true
		}
	}
	if len(keys) == 0 || len(deliveredText(live[1:])) != 40*1024 {
		t.Fatal("incomplete or repeated live transcript")
	}
	restarted := New(d.cfg, d.logger)
	listed, err := restarted.messageReports.list()
	if err != nil || len(listed) != len(live)-1 {
		t.Fatalf("durable batches=%d err=%v", len(listed), err)
	}
	online.Store(true)
	if err := restarted.flushMessageReportsForTask(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	// A second pass already holding the same list must not resend an ACKed batch.
	if _, err := restarted.deliverMessageReport(t.Context(), listed[0], 0); err != nil {
		t.Fatal(err)
	}
	for _, batch := range server.snapshot()[len(live):] {
		if batch.FlushIntervalMs != 0 {
			t.Fatalf("replay reported stale flush timing: %d", batch.FlushIntervalMs)
		}
		for _, m := range batch.Messages {
			if !keys[m.IdempotencyKey] {
				t.Fatalf("unexpected replay key: %q", m.IdempotencyKey)
			}
			delete(keys, m.IdempotencyKey)
		}
	}
	if len(keys) != 0 {
		t.Fatal("not all queued frames replayed")
	}
}
