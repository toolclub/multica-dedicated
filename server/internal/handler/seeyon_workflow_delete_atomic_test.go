package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Interleave a real rework after the preflight read has obtained the old
// accepted node. Transaction-bound queries bypass this pool-only seam.
type deletionPreflightDB struct {
	db.DBTX
	issue pgtype.UUID
	once  sync.Once
	after func() error
}

type deletionEffectsFixture struct {
	issue, task, agent, run, reservation string
	periodStart                          time.Time
}

func deletionEffects(t *testing.T, status string) deletionEffectsFixture {
	t.Helper()
	agent, runtime, _ := createRuntimeGuardAgent(t, context.Background())
	issue := dbfx.Issue(t, "Atomic deletion side effects")
	task := dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "status": status})
	autopilot := dbfx.Insert(t, "autopilot", testutil.Cols{"workspace_id": testWorkspaceID, "title": "Deletion quota fixture", "assignee_id": agent, "created_by_type": "member", "created_by_id": testUserID, "execution_mode": "run_only"})
	start := time.Now().UTC().Truncate(time.Microsecond)
	end := start.Add(time.Hour)
	dbfx.InsertNoID(t, "autopilot_quota_period", testutil.Cols{"workspace_id": testWorkspaceID, "period_start": start, "period_end": end, "reserved_count": 1}, "workspace_id=$1 AND period_start=$2", testWorkspaceID, start)
	reservation := dbfx.Insert(t, "autopilot_quota_reservation", testutil.Cols{"workspace_id": testWorkspaceID, "period_start": start, "period_end": end, "policy_revision": 1, "subscription_version": 1, "source": "api", "idempotency_key": task, "state": "reserved"})
	run := dbfx.Insert(t, "autopilot_run", testutil.Cols{"autopilot_id": autopilot, "source": "api", "status": "running", "issue_id": issue, "task_id": task, "quota_reservation_id": reservation})
	return deletionEffectsFixture{issue: issue, task: task, agent: agent, run: run, reservation: reservation, periodStart: start}
}

func deletionEventBus(t *testing.T, h *Handler) chan events.Event {
	t.Helper()
	oldBus := h.TaskService.Bus
	bus := events.New()
	h.TaskService.Bus = bus
	h.Bus = bus
	t.Cleanup(func() { h.TaskService.Bus = oldBus })
	result := make(chan events.Event, 10)
	bus.Subscribe(protocol.EventTaskCancelled, func(e events.Event) { result <- e })
	return result
}

func assertDeletionEffectsUnchanged(t *testing.T, f deletionEffectsFixture, events chan events.Event) {
	t.Helper()
	task, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(f.task))
	if err != nil || task.Status != "queued" {
		t.Fatalf("failed deletion changed task: %s / %v", task.Status, err)
	}
	var runStatus, reservationState string
	if err := testPool.QueryRow(context.Background(), "SELECT status FROM autopilot_run WHERE id=$1", f.run).Scan(&runStatus); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(context.Background(), "SELECT state FROM autopilot_quota_reservation WHERE id=$1", f.reservation).Scan(&reservationState); err != nil {
		t.Fatal(err)
	}
	var reserved int
	if err := testPool.QueryRow(context.Background(), "SELECT reserved_count FROM autopilot_quota_period WHERE workspace_id=$1 AND period_start=$2", testWorkspaceID, f.periodStart).Scan(&reserved); err != nil {
		t.Fatal(err)
	}
	if runStatus != "running" || reservationState != "reserved" || reserved != 1 || len(events) != 0 {
		t.Fatalf("failed deletion leaked effects: run=%s reservation=%s reserved=%d events=%d", runStatus, reservationState, reserved, len(events))
	}
	if _, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(f.issue)); err != nil {
		t.Fatal("failed deletion removed issue", err)
	}
}

func TestIssueDeletionPublishesCancelledSnapshotsAfterCommit(t *testing.T) {
	for _, status := range []string{"queued", "dispatched", "running", "waiting_local_directory", "deferred"} {
		t.Run(status, func(t *testing.T) {
			f := deletionEffects(t, status)
			h := *testHandler
			observed := deletionEventBus(t, &h)
			req := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+f.issue, nil), "id", f.issue)
			testutil.Call(t, h.DeleteIssue, req).Want(http.StatusNoContent)
			if _, err := h.Queries.GetAgentTask(context.Background(), parseUUID(f.task)); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("task cascade did not finish: %v", err)
			}
			if len(observed) != 1 {
				t.Fatalf("expected one postcommit cancellation, got %d", len(observed))
			}
			e := <-observed
			payload, ok := e.Payload.(map[string]any)
			if !ok || e.TaskID != f.task || e.WorkspaceID != testWorkspaceID || payload["issue_id"] != f.issue || payload["status"] != "cancelled" {
				t.Fatalf("deleted task lost cancellation snapshot: %+v", e)
			}
			var runStatus, reservationState string
			var issueNull bool
			if err := testPool.QueryRow(context.Background(), "SELECT status,issue_id IS NULL FROM autopilot_run WHERE id=$1", f.run).Scan(&runStatus, &issueNull); err != nil {
				t.Fatal(err)
			}
			if err := testPool.QueryRow(context.Background(), "SELECT state FROM autopilot_quota_reservation WHERE id=$1", f.reservation).Scan(&reservationState); err != nil {
				t.Fatal(err)
			}
			var reserved int
			if err := testPool.QueryRow(context.Background(), "SELECT reserved_count FROM autopilot_quota_period WHERE workspace_id=$1 AND period_start=$2", testWorkspaceID, f.periodStart).Scan(&reserved); err != nil {
				t.Fatal(err)
			}
			if runStatus != "failed" || !issueNull || reservationState != "released" || reserved != 0 {
				t.Fatalf("native quota settlement lost: %s/%t/%s/%d", runStatus, issueNull, reservationState, reserved)
			}
		})
	}
}

func TestIssueDeletionDoesNotWaitBehindTaskOrQuotaCallbacks(t *testing.T) {
	for _, lock := range []string{"task", "autopilot_run", "reservation", "period"} {
		t.Run(lock, func(t *testing.T) {
			f := deletionEffects(t, "queued")
			h := *testHandler
			observed := deletionEventBus(t, &h)
			tx, err := testPool.Begin(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			query, id := "SELECT id FROM agent_task_queue WHERE id=$1 FOR UPDATE", f.task
			switch lock {
			case "autopilot_run":
				query, id = "SELECT id FROM autopilot_run WHERE id=$1 FOR UPDATE", f.run
			case "reservation":
				query, id = "SELECT id FROM autopilot_quota_reservation WHERE id=$1 FOR UPDATE", f.reservation
			case "period":
				query, id = "SELECT p.workspace_id FROM autopilot_quota_period p JOIN autopilot_quota_reservation r ON r.workspace_id=p.workspace_id AND r.period_start=p.period_start AND r.period_end=p.period_end WHERE r.id=$1 FOR UPDATE OF p", f.reservation
			}
			if _, err := tx.Exec(context.Background(), query, id); err != nil {
				t.Fatal(err)
			}
			req := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+f.issue, nil), "id", f.issue)
			ctx, cancel := context.WithTimeout(req.Context(), 3*time.Second)
			defer cancel()
			req = req.WithContext(ctx)
			var out map[string]any
			testutil.Call(t, h.DeleteIssue, req).Want(http.StatusConflict).JSON(&out)
			if out["code"] != "workflow_resource_busy" {
				t.Fatal(out)
			}
			assertDeletionEffectsUnchanged(t, f, observed)
			if err := tx.Rollback(context.Background()); err != nil {
				t.Fatal(err)
			}
			req = withURLParam(newRequest(http.MethodDelete, "/api/issues/"+f.issue, nil), "id", f.issue)
			testutil.Call(t, h.DeleteIssue, req).Want(http.StatusNoContent)
			if len(observed) != 1 {
				t.Fatal("retry did not publish exactly one cancellation")
			}
		})
	}
}

type failIssueDeleteStarter struct{ inner txStarter }

func (s failIssueDeleteStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.inner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return failIssueDeleteTx{Tx: tx}, nil
}

type failIssueDeleteTx struct{ pgx.Tx }

func (tx failIssueDeleteTx) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(query, "-- name: DeleteIssue :exec") {
		return pgconn.CommandTag{}, errors.New("injected delete failure after cancellation")
	}
	return tx.Tx.Exec(ctx, query, args...)
}

func TestIssueDeletionFailureRollsBackCancellationAndQuota(t *testing.T) {
	f := deletionEffects(t, "queued")
	h := *testHandler
	h.TxStarter = failIssueDeleteStarter{inner: testPool}
	observed := deletionEventBus(t, &h)
	req := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+f.issue, nil), "id", f.issue)
	testutil.Call(t, h.DeleteIssue, req).Want(http.StatusInternalServerError)
	assertDeletionEffectsUnchanged(t, f, observed)
}

func (d *deletionPreflightDB) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	row := d.DBTX.QueryRow(ctx, query, args...)
	if strings.Contains(query, "-- name: SeeyonWorkflowNodeForDescendantIssue :one") && len(args) > 1 && args[1] == d.issue {
		return &deletionPreflightRow{Row: row, after: func() error { var err error; d.once.Do(func() { err = d.after() }); return err }}
	}
	return row
}

type deletionPreflightRow struct {
	pgx.Row
	after func() error
}

func (r *deletionPreflightRow) Scan(dest ...any) error {
	if err := r.Row.Scan(dest...); err != nil {
		return err
	}
	return r.after()
}

func TestWorkflowDeleteRechecksBeforeCancellingNewRound(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprintf("batch=%t", batch), func(t *testing.T) {
			op, agent := managedWakeupFixture(t, false)
			ctx := context.Background()
			dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='accepted',accepted_issue_revision=1 WHERE document_id=$1", op.DocumentID)
			dbfx.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", op.IssueID)
			ordinary := dbfx.Issue(t, "Unrelated batch work")
			otherTask := dbfx.Task(t, uuidToString(agent.ID), testutil.Cols{"issue_id": ordinary, "runtime_id": uuidToString(agent.RuntimeID), "status": "queued"})
			var newTask pgtype.UUID
			wrapped := &deletionPreflightDB{DBTX: testPool, issue: op.IssueID}
			wrapped.after = func() error {
				o := &workflows.Orchestrator{Q: testHandler.Queries, TX: testPool, Executor: testHandler}
				s, err := o.Status(ctx, op.WorkspaceID, op.DocumentID)
				if err != nil {
					return err
				}
				if _, err = o.Rework(ctx, op.WorkspaceID, op.DocumentID, parseUUID(testUserID), s.Version, op.NodeID, "A new round starts after delete preflight"); err != nil {
					return err
				}
				if _, err = o.Reconcile(ctx, op.WorkspaceID, op.DocumentID); err != nil {
					return err
				}
				n, err := testHandler.Queries.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID})
				if err != nil {
					return err
				}
				if n.Round != 2 || n.State != workflows.NodeRunning || !n.RunID.Valid {
					return fmt.Errorf("rework did not dispatch: %+v", n)
				}
				newTask = n.RunID
				return nil
			}
			h := *testHandler
			h.Queries = db.New(wrapped)
			oldBus := h.TaskService.Bus
			bus := events.New()
			h.TaskService.Bus = bus
			h.Bus = bus
			t.Cleanup(func() { h.TaskService.Bus = oldBus })
			cancelled := make(chan events.Event, 10)
			bus.Subscribe(protocol.EventTaskCancelled, func(e events.Event) { cancelled <- e })
			req := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+uuidToString(op.IssueID), nil), "id", uuidToString(op.IssueID))
			var response map[string]any
			if batch {
				req = newRequest(http.MethodPost, "/api/issues/batch-delete", map[string]any{"issue_ids": []string{ordinary, uuidToString(op.IssueID)}})
				testutil.Call(t, h.BatchDeleteIssues, req).Want(http.StatusConflict).JSON(&response)
			} else {
				testutil.Call(t, h.DeleteIssue, req).Want(http.StatusConflict).JSON(&response)
			}
			if response["code"] != "workflow_managed_issue_delete_forbidden" {
				t.Fatal(response)
			}
			if !newTask.Valid {
				t.Fatal("preflight/rework interleaving did not run")
			}
			for _, id := range []pgtype.UUID{newTask, parseUUID(otherTask)} {
				task, err := testHandler.Queries.GetAgentTask(ctx, id)
				if err != nil || task.Status != "queued" {
					t.Fatalf("rejected deletion cancelled task %s: %s / %v", uuidToString(id), task.Status, err)
				}
			}
			if len(cancelled) != 0 {
				t.Fatalf("rejected deletion broadcast %d cancellations", len(cancelled))
			}
			if _, err := testHandler.Queries.GetIssue(ctx, op.IssueID); err != nil {
				t.Fatal("rejected deletion removed managed issue", err)
			}
			if _, err := testHandler.Queries.GetIssue(ctx, parseUUID(ordinary)); err != nil {
				t.Fatal("rejected batch removed unrelated issue", err)
			}
		})
	}
}
