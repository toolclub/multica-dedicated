package workflows

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type reworkTestSender struct {
	*planUpdateExecutor
	notify func(string, string)
}

func (s *reworkTestSender) CanSupplementWorkflowRun(_ context.Context, ws, agent, user pgtype.UUID) bool {
	return str(ws) == s.f.ws && agent.Valid && str(user) == s.f.user
}

func (s *reworkTestSender) NotifyWorkflowSupplement(runtime, run string) {
	s.notify(runtime, run)
}

func setupReworkDelivery(t *testing.T) (managedGuardFixture, *Orchestrator, *planUpdateExecutor, pgtype.UUID) {
	t.Helper()
	f, o, graph, executor, primary := setupPlanUpdate(t)
	f.node.Round = 2
	if err := putNode(t.Context(), f.q, f.node); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE seeyon_workflow_run SET round=2 WHERE task_id=$1", primary)
	f.Exec(t, "UPDATE agent_runtime SET provider='codex' WHERE id=$1", f.runtime)
	notes := mergeWorkflowReworkContext("Original scope", "", graph, []db.SeeyonWorkflowNode{f.node}, map[string][]string{"work": {"Test departments"}})
	f.Exec(t, "UPDATE seeyon_workflow_execution SET request_context=$2 WHERE document_id=$1", f.document, notes)
	return f, o, executor, primary
}

func TestReworkSupplementFollowsCurrentAttempt(t *testing.T) {
	for _, scenario := range []string{"running", "between claim and start", "unsupported daemon", "Pi", "retry", "ended before submit", "accepted before submit", "ended before ack", "provider rejected", "no sender", "queued operation"} {
		t.Run(scenario, func(t *testing.T) {
			f, o, executor, primary := setupReworkDelivery(t)
			ctx := t.Context()
			n := f.node
			run := primary
			if scenario == "retry" {
				f.Exec(t, "UPDATE agent_task_queue SET status='failed',completed_at=now() WHERE id=$1", primary)
				run = uid(f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "retry_of_task_id": primary, "status": "running", "started_at": testutil.Raw("now()")}))
				if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: run, WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch}); err != nil {
					t.Fatal(err)
				}
			}
			f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", f.issue)
			f.Cleanup(t, "DELETE FROM task_supplement WHERE task_id=$1", run)
			f.Cleanup(t, "DELETE FROM task_supplement_capability WHERE task_id=$1", run)
			switch scenario {
			case "between claim and start", "unsupported daemon":
				f.Exec(t, "UPDATE agent_task_queue SET status='dispatched',started_at=NULL,dispatched_at=now() WHERE id=$1", run)
			case "Pi":
				f.Exec(t, "UPDATE agent_runtime SET provider='pi' WHERE id=$1", f.runtime)
			case "ended before submit", "accepted before submit":
				if scenario == "accepted before submit" {
					nativeMemberStatus(t, f.apiFixture, str(n.IssueID), "done")
				}
				f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", run)
			default:
				f.Exec(t, "INSERT INTO task_supplement_capability(task_id,workspace_id,issue_id,capability) VALUES ($1,$2,$3,'task-supplement-v1')", run, n.WorkspaceID, f.issue)
			}
			notified := 0
			o.Executor = &reworkTestSender{executor, func(runtime, task string) {
				notified++
				if runtime != str(f.runtime) || task != str(run) || f.Count(t, "SELECT count(*) FROM task_supplement WHERE task_id=$1", run) != 1 {
					t.Fatal("notification fired before commit or targeted the wrong attempt")
				}
			}}
			if scenario == "no sender" {
				o.Executor = executor
			}
			s, err := o.Status(ctx, n.WorkspaceID, n.DocumentID)
			s = mustStatus(t, s, err)
			if scenario == "retry" {
				got := nodeState(t, s, n.NodeID)
				if !got.ReworkPendingDelivery || got.RunStatus != "running" {
					t.Errorf("retry is active but not offered for supplementary requests: %+v", got)
				}
			}
			obs := context.WithValue(ctx, nodeCommandObservationKey{}, nodeCommandObservation{round: n.Round, epoch: n.DispatchEpoch, amendment: true})
			const reason = "还要测停用部门"
			if scenario == "retry" {
				obs = WithOperationActor(obs, "agent", f.agent, primary)
			}
			post := func() ExecutionStatus {
				t.Helper()
				submit := o.Rework
				if scenario == "queued operation" {
					submit = o.QueueWorkflowRework
				}
				result, err := submit(obs, n.WorkspaceID, n.DocumentID, uid(f.user), s.Version, n.NodeID, reason)
				return mustStatus(t, result, err)
			}
			check := func(want string) {
				t.Helper()
				latest, err := o.Status(ctx, n.WorkspaceID, n.DocumentID)
				got := nodeState(t, mustStatus(t, latest, err), n.NodeID)
				if got.Round != 2 || got.RunID != str(primary) || !containsString(got.ReworkRequests, reason) || len(got.ReworkDeliveries) != 1 || got.ReworkDeliveries[0] != (ReworkDelivery{Reason: reason, Status: want}) {
					t.Fatalf("want %s for same round: %+v", want, got)
				}
			}
			post()
			post()
			if scenario == "retry" {
				params := db.SeeyonTaskWorkflowReceiptsParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, TaskID: primary}
				rows, err := f.q.SeeyonTaskWorkflowReceipts(ctx, params)
				if err != nil || len(rows) != 1 || rows[0].Kind != OperationRework || rows[0].State != OperationCompleted || rows[0].NodeID != n.NodeID || rows[0].Round != n.Round || rows[0].Amendment != "true" {
					t.Fatalf("unexpected operation receipt: %+v, %v", rows, err)
				}
				params.TaskID = run
				if rows, err = f.q.SeeyonTaskWorkflowReceipts(ctx, params); err != nil || len(rows) != 0 {
					t.Fatalf("receipt attributed to delivery target instead of caller: %+v, %v", rows, err)
				}
			}
			switch scenario {
			case "Pi", "ended before submit", "accepted before submit", "no sender":
				check("not_delivered")
				if scenario == "Pi" {
					nativeMemberStatus(t, f.apiFixture, str(n.IssueID), "done")
					check("not_delivered")
				}
				if notified != 0 {
					t.Fatal("unsupported or ended run received a wakeup")
				}
				return
			}
			check("pending")
			if notified != 1 {
				t.Fatalf("got %d notifications", notified)
			}
			if scenario == "between claim and start" || scenario == "unsupported daemon" {
				if _, err := f.q.StartAgentTaskWithSupplement(ctx, db.StartAgentTaskWithSupplementParams{TaskID: run, EnableTaskSupplement: scenario != "unsupported daemon"}); err != nil {
					t.Fatal(err)
				}
				if scenario == "unsupported daemon" {
					check("not_delivered")
					return
				}
			}
			msg, err := f.q.ClaimNextTaskSupplement(ctx, db.ClaimNextTaskSupplementParams{TaskID: run, IncludeAgentAuthored: true})
			if err != nil || !strings.Contains(msg.Content, reason) {
				t.Fatalf("claim: %+v %v", msg, err)
			}
			if scenario == "retry" && msg.AgentName == "" {
				t.Fatal("agent appeared as a human author")
			}
			if _, err := f.q.ClaimNextTaskSupplement(ctx, db.ClaimNextTaskSupplementParams{TaskID: run, IncludeAgentAuthored: true}); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatal("replayed supplement", err)
			}
			check("pending")
			if scenario == "provider rejected" {
				if _, err := f.q.AckTaskSupplementFailed(ctx, db.AckTaskSupplementFailedParams{TaskID: run, CommentID: msg.CommentID, FailureReason: pgtype.Text{String: "provider_rejected", Valid: true}}); err != nil {
					t.Fatal(err)
				}
				check("failed")
				return
			}
			if scenario == "ended before ack" {
				f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", run)
				if _, err := f.q.SettleTerminalTaskSupplements(ctx, []pgtype.UUID{run}); err != nil {
					t.Fatal(err)
				}
				check("not_delivered")
			}
			if _, err := f.q.AckTaskSupplementDelivered(ctx, db.AckTaskSupplementDeliveredParams{TaskID: run, CommentID: msg.CommentID}); err != nil {
				t.Fatal(err)
			}
			check("delivered")
		})
	}
}

// Hold the Issue before the workflow guard, exactly as a native status write
// does. Waiting for a real blocked backend makes the ordering deterministic.
func TestWorkflowAmendmentSerializesWithNativeCompletion(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "queued"}[queued], func(t *testing.T) {
			f, o, x, task := setupReworkDelivery(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			n := f.node
			f.Exec(t, "INSERT INTO task_supplement_capability(task_id,workspace_id,issue_id,capability) VALUES ($1,$2,$3,'task-supplement-v1')", task, n.WorkspaceID, n.IssueID)
			f.Cleanup(t, "DELETE FROM task_supplement_capability WHERE task_id=$1", task)
			f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", n.IssueID)
			f.Cleanup(t, "DELETE FROM task_supplement WHERE task_id=$1", task)
			s, err := o.Status(ctx, n.WorkspaceID, n.DocumentID)
			s = mustStatus(t, s, err)
			o.Executor = &reworkTestSender{x, func(_, _ string) { t.Error("notified a completed attempt") }}
			tx, err := f.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			q := f.q.WithTx(tx)
			issue, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: n.IssueID, WorkspaceID: n.WorkspaceID})
			if err != nil {
				t.Fatal(err)
			}
			obs := context.WithValue(ctx, nodeCommandObservationKey{}, nodeCommandObservation{round: n.Round, epoch: n.DispatchEpoch, amendment: true, issueRevision: issue.Revision})
			submit := o.Rework
			if queued {
				submit = o.QueueWorkflowRework
			}
			const reason = "Also test disabled departments"
			result := make(chan error, 1)
			go func() {
				_, err := submit(obs, n.WorkspaceID, n.DocumentID, uid(f.user), s.Version, n.NodeID, reason)
				result <- err
			}()
			awaitReferenceDeletionLock(t, ctx, f.apiFixture, tx.Conn().PgConn().PID())
			status := "done"
			write, err := (StatusIntent{Mode: statusAdvance, Round: n.Round, Epoch: n.DispatchEpoch, IssueRevision: issue.Revision}).Context(WithIssueGuardContext(ctx), &status)
			if err != nil {
				t.Fatal(err)
			}
			params := db.UpdateIssueParams{ID: issue.ID, ProjectID: issue.ProjectID, ParentIssueID: issue.ParentIssueID, AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID, Status: pgtype.Text{String: status, Valid: true}}
			if err := GuardIssueUpdate(write, q, params); err != nil {
				t.Fatal(err)
			}
			updated, err := q.UpdateIssueStatus(write, db.UpdateIssueStatusParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID, Status: status})
			if err != nil {
				t.Fatal(err)
			}
			if err := RecordManagedIssueUpdate(write, q, updated, pgtype.UUID{}, true); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-result; err != nil {
				t.Fatal(err)
			}
			latest, err := submit(obs, n.WorkspaceID, n.DocumentID, uid(f.user), s.Version, n.NodeID, reason)
			got := nodeState(t, mustStatus(t, latest, err), n.NodeID)
			if got.State != NodeAccepted || got.Round != 2 || got.DispatchEpoch != n.DispatchEpoch+1 || len(got.ReworkDeliveries) != 1 || got.ReworkDeliveries[0].Status != "not_delivered" || !containsString(got.ReworkRequests, reason) {
				t.Fatalf("concurrent amendment changed acceptance or lost its receipt: %+v", got)
			}
		})
	}
}

func TestWorkflowAmendmentDoesNotRestartOrSteerALaterRound(t *testing.T) {
	f, o, _, primary := setupReworkDelivery(t)
	ctx := t.Context()
	n := f.node
	const reason = "Only applicable to the previous correction"
	previous := context.WithValue(ctx, nodeCommandObservationKey{}, nodeCommandObservation{round: n.Round, epoch: n.DispatchEpoch, issueRevision: 12, amendment: true})
	f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", primary)
	nativeMemberStatus(t, f.apiFixture, str(f.issue), "done")
	s, err := o.Status(ctx, n.WorkspaceID, n.DocumentID)
	s = mustStatus(t, s, err)
	before, err := o.Rework(ctx, n.WorkspaceID, n.DocumentID, uid(f.user), s.Version, n.NodeID, "New review requires rework")
	before = mustStatus(t, before, err)
	if nodeState(t, before, n.NodeID).Round != 3 {
		t.Fatal("fresh request should start round three")
	}
	for range 2 {
		latest, err := o.Rework(previous, n.WorkspaceID, n.DocumentID, uid(f.user), s.Version, n.NodeID, reason)
		got := nodeState(t, mustStatus(t, latest, err), n.NodeID)
		if got.Round != 3 || latest.Generation != before.Generation || containsString(got.ReworkRequests, reason) || len(got.ReworkDeliveries) > 0 {
			t.Fatalf("previous round changed the new dispatch: %+v", got)
		}
	}
	if count := f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id=$2 AND kind='rework' AND round=2 AND payload->>'reason'=$3", n.DocumentID, n.NodeID, reason); count != 1 {
		t.Fatalf("expected one historical receipt, got %d", count)
	}
}

func TestReworkAmendmentDoesNotWaitForUnsupportedRuntime(t *testing.T) {
	for _, state := range []string{"queued", "dispatched", "running"} {
		t.Run(state, func(t *testing.T) {
			f, o, x, task := setupReworkDelivery(t)
			n := f.node
			ctx := t.Context()
			f.Exec(t, "UPDATE agent_runtime SET provider='qoder_cloud' WHERE id=$1", f.runtime)
			f.Exec(t, "UPDATE agent_task_queue SET status=$2, started_at=CASE WHEN $2='running' THEN now() END WHERE id=$1", task, state)
			o.Executor = &reworkTestSender{x, func(_, _ string) { t.Error("unexpected delivery notification") }}
			s, err := o.Status(ctx, n.WorkspaceID, n.DocumentID)
			s = mustStatus(t, s, err)

			// Qoder locks its started/completing task before syncing the Issue.
			// An amendment already holds that Issue and must not wait in reverse.
			lifecycle, err := f.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer lifecycle.Rollback(ctx)
			if state != "queued" {
				if _, err = lifecycle.Exec(ctx, "SELECT id FROM agent_task_queue WHERE id=$1 FOR UPDATE", task); err != nil {
					t.Fatal(err)
				}
			}
			submit, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			obs := context.WithValue(submit, nodeCommandObservationKey{}, nodeCommandObservation{round: n.Round, epoch: n.DispatchEpoch, amendment: true})
			const reason = "Check disabled departments"
			latest, err := o.Rework(obs, n.WorkspaceID, n.DocumentID, uid(f.user), s.Version, n.NodeID, reason)
			got := nodeState(t, mustStatus(t, latest, err), n.NodeID)
			if got.Round != n.Round || got.RunID != str(task) || !containsString(got.ReworkRequests, reason) {
				t.Fatalf("amendment lost the original dispatch: %+v", got)
			}
			if state == "queued" {
				if len(got.ReworkDeliveries) != 0 {
					t.Fatalf("queued work reads initial scope, got %+v", got.ReworkDeliveries)
				}
				return
			}
			if len(got.ReworkDeliveries) != 1 || got.ReworkDeliveries[0].Status != "not_delivered" {
				t.Fatalf("unsupported running task: %+v", got.ReworkDeliveries)
			}
			if _, err := f.q.WithTx(lifecycle).LockQoderTaskIssue(ctx, task); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLateReworkAmendmentIsNotAnAcceptedInstruction(t *testing.T) {
	f, o, doc, _, _ := setupOrchestration(t)
	ctx := t.Context()
	ws, id, user := uid(f.ws), uid(doc), uid(f.user)
	start, err := o.Status(ctx, ws, id)
	start = mustStatus(t, start, err)
	if _, err = o.Confirm(ctx, ws, id, user, start.PlanHash, false); err != nil {
		t.Fatal(err)
	}
	s, err := o.Reconcile(ctx, ws, id)
	s = mustStatus(t, s, err)
	const approved = "Cover the current department"
	const late = "Also include disabled departments"
	if _, err := o.Rework(ctx, ws, id, user, s.Version, "a", approved); err != nil {
		t.Fatal(err)
	}
	s, err = o.Reconcile(ctx, ws, id)
	s = mustStatus(t, s, err)
	a := nodeState(t, s, "a")
	obs := context.WithValue(ctx, nodeCommandObservationKey{}, nodeCommandObservation{round: a.Round, epoch: a.DispatchEpoch, amendment: true})
	nativeMemberStatus(t, f, a.IssueID, "done")
	scope := func() string {
		t.Helper()
		ex, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
		if err != nil {
			t.Fatal(err)
		}
		return ex.RequestContext
	}
	before := scope()
	latest, err := o.Rework(obs, ws, id, user, s.Version, "a", late)
	latest = mustStatus(t, latest, err)
	after := scope()
	if before != after {
		t.Error("an unreviewed correction changed the confirmed scope")
	}
	for _, child := range []string{"b", "c", "d"} {
		n := nodeState(t, latest, child)
		input := dispatchWorkflowRequestContext(after, child, n.Round)
		if !strings.Contains(input, approved) || strings.Contains(input, late) || containsString(n.ReworkRequests, late) {
			t.Errorf("incorrect handoff to %s: %s", child, input)
		}
	}
	forAgent, err := o.status(ctx, ws, id, false)
	agentNode := nodeState(t, mustStatus(t, forAgent, err), "a")
	if containsString(agentNode.ReworkRequests, late) || len(agentNode.ReworkDeliveries) > 0 {
		t.Fatal("an archived amendment entered the agent observation")
	}
	got := nodeState(t, latest, "a")
	if got.Round != a.Round || got.State != NodeAccepted || !containsString(got.ReworkRequests, late) || len(got.ReworkDeliveries) != 1 || got.ReworkDeliveries[0] != (ReworkDelivery{Reason: late, Status: "not_delivered"}) {
		t.Fatalf("missing local receipt on accepted node: %+v", got)
	}
}
