package workflows

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCurrentReworkRoundBeforeHumanDeliveryKeepsItsDispatch(t *testing.T) {
	f, o, doc, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, id, user := uid(f.ws), uid(doc), uid(f.user)
	s, err := o.Status(ctx, ws, id)
	s = mustStatus(t, s, err)
	_, err = o.Confirm(ctx, ws, id, user, s.PlanHash, false)
	if err != nil {
		t.Fatal(err)
	}
	s, err = o.Reconcile(ctx, ws, id)
	s = mustStatus(t, s, err)
	request := func(source ExecutionStatus, reason string) ExecutionStatus {
		t.Helper()
		n := nodeState(t, source, "a")
		s, err := o.Rework(WithNodeCommandObservation(ctx, n.Round, n.DispatchEpoch), ws, id, user, source.Version, "a", reason)
		return mustStatus(t, s, err)
	}
	s = request(s, "First reviewer requests revised scope")
	// Asking again before the worker even attempts the scheduled round must
	// not supersede its pending dispatch or churn the execution generation.
	before := s
	s = request(s, "Keep the department boundary")
	if s.Generation != before.Generation || s.Version != before.Version {
		t.Errorf("second request changed a not-yet-started dispatch: before=%d/%d after=%d/%d", before.Generation, before.Version, s.Generation, s.Version)
	}
	s, err = o.Reconcile(ctx, ws, id)
	s = mustStatus(t, s, err)
	if n := nodeState(t, s, "a"); !n.ReworkPendingDelivery || n.State != NodeRunning || n.Round != 2 || n.RunID != "" {
		t.Fatalf("human rework not dispatched: %+v", n)
	}
	before = s
	current := nodeState(t, s, "a")
	issue, err := f.q.GetIssue(ctx, uid(current.IssueID))
	if err != nil {
		t.Fatal(err)
	}
	firstObservation := context.WithValue(ctx, nodeCommandObservationKey{}, nodeCommandObservation{round: current.Round, epoch: current.DispatchEpoch, issueRevision: issue.Revision})
	s, err = o.Rework(firstObservation, ws, id, user, s.Version, "a", "Also check nested departments")
	s = mustStatus(t, s, err)
	if n := nodeState(t, s, "a"); n.Round != 2 || n.State != NodeRunning || !containsString(n.ReworkRequests, "Also check nested departments") || s.Generation != before.Generation {
		t.Fatalf("duplicate click restarted already-opened human work: %+v", n)
	}
	setWorkflowIssueState(t, f, g, "a", "in_review")
	s, err = o.Reconcile(ctx, ws, id)
	s = mustStatus(t, s, err)
	if n := nodeState(t, s, "a"); n.State != NodeReview {
		t.Fatalf("new delivery missing: %+v", n)
	}
	replayed, err := o.Rework(firstObservation, ws, id, user, before.Version, "a", "Also check nested departments")
	replayed = mustStatus(t, replayed, err)
	if n := nodeState(t, replayed, "a"); n.Round != 2 || n.State != NodeReview || n.ReworkPendingDelivery {
		t.Fatalf("replayed amendment returned the new delivery: %+v", n)
	}
	issue, err = f.q.GetIssue(ctx, uid(current.IssueID))
	if err != nil {
		t.Fatal(err)
	}
	freshReview := context.WithValue(ctx, nodeCommandObservationKey{}, nodeCommandObservation{round: current.Round, epoch: current.DispatchEpoch, issueRevision: issue.Revision})
	s, err = o.Rework(freshReview, ws, id, user, s.Version, "a", "Also check nested departments")
	s = mustStatus(t, s, err)
	if n := nodeState(t, s, "a"); n.Round != 3 {
		t.Fatalf("actual subsequent delivery could not be returned: %+v", n)
	}
}

// The old CLI has no per-delivery flags. Replaying its exact amendment after
// a delivery must return the receipt instead of starting another round.
func TestUnversionedReworkAmendmentReplayAfterDelivery(t *testing.T) {
	f, o, doc, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, id, user := uid(f.ws), uid(doc), uid(f.user)
	s, err := o.Status(ctx, ws, id)
	s = mustStatus(t, s, err)
	if _, err = o.Confirm(ctx, ws, id, user, s.PlanHash, false); err != nil {
		t.Fatal(err)
	}
	s, err = o.Reconcile(ctx, ws, id)
	s = mustStatus(t, s, err)
	if _, err = o.Rework(ctx, ws, id, user, s.Version, "a", "Return first delivery"); err != nil {
		t.Fatal(err)
	}
	s, err = o.Reconcile(ctx, ws, id)
	s = mustStatus(t, s, err)
	version := s.Version
	if _, err = o.Rework(ctx, ws, id, user, version, "a", "Also cover departments"); err != nil {
		t.Fatal(err)
	}
	setWorkflowIssueState(t, f, g, "a", "in_review")
	if _, err = o.Reconcile(ctx, ws, id); err != nil {
		t.Fatal(err)
	}
	s, err = o.Rework(ctx, ws, id, user, version, "a", "Also cover departments")
	if got := nodeState(t, mustStatus(t, s, err), "a"); got.Round != 2 || got.State != NodeReview {
		t.Fatalf("old retry returned the new delivery: %+v", got)
	}
}

func TestRepeatedReworkWhileAgentAndSquadAreQueuedKeepsRun(t *testing.T) {
	for _, kind := range []string{"agent", "squad"} {
		t.Run(kind, func(t *testing.T) {
			f, o, _, executor, primary := setupPlanUpdate(t)
			ctx := context.Background()
			ws, id, user := uid(f.ws), f.document, uid(f.user)
			f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", primary)
			assignee := Assignee{Type: kind, ID: str(f.agent)}
			runFields := testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "queued"}
			if kind == "squad" {
				assignee.ID = f.Squad(t, "Address book squad", str(f.agent))
				runFields["squad_id"] = assignee.ID
				runFields["is_leader_task"] = true
			}
			configureCollaborationNode(t, f, assignee, NodeRunning, "in_progress")
			s, err := o.Status(ctx, ws, id)
			s = mustStatus(t, s, err)
			s, err = o.Rework(ctx, ws, id, user, s.Version, "work", "Change the interface scope")
			s = mustStatus(t, s, err)
			n := nodeState(t, s, "work")
			run := f.Task(t, str(f.agent), runFields)
			if err = f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(run), WorkspaceID: ws, DocumentID: id, NodeID: "work", Round: n.Round, DispatchEpoch: n.DispatchEpoch}); err != nil {
				t.Fatal(err)
			}
			f.Exec(t, "UPDATE issue SET assignee_type=$2,status='in_progress' WHERE id=$1", f.issue, kind)
			f.Exec(t, "UPDATE seeyon_workflow_node SET state='running',run_id=$2,dispatched_issue_revision=1 WHERE document_id=$1 AND node_id='work'", id, run)
			obs := WithNodeCommandObservation(ctx, n.Round, n.DispatchEpoch)
			next, err := o.Rework(obs, ws, id, user, s.Version, "work", "Review authorization too")
			next = mustStatus(t, next, err)
			queued, err := o.QueueWorkflowRework(obs, ws, id, user, next.Version, "work", "Recheck related output")
			queued = mustStatus(t, queued, err)
			if err = o.advancePlanUpdate(ctx, ws, id); err != nil {
				t.Fatal(err)
			}
			n = nodeState(t, queued, "work")
			if n.Round != 2 || n.RunID != run || queued.PlanUpdatePending || len(executor.cancelled) > 0 || !containsString(n.ReworkRequests, "Recheck related output") {
				t.Fatalf("queued work was replaced: %+v stopped=%v", n, executor.cancelled)
			}
			if got := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='queued' AND started_at IS NULL", run); got != 1 {
				t.Fatal("original dispatch no longer claimable")
			}
			f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", run)
			current, err := o.Rework(obs, ws, id, user, queued.Version, "work", "Check the running revision too")
			current = mustStatus(t, current, err)
			if active := nodeState(t, current, "work"); active.Round != 2 || active.RunID != run || !active.ReworkPendingDelivery {
				t.Fatalf("current work was interrupted: %+v", active)
			}
			f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", run)
			next, err = o.Rework(obs, ws, id, user, current.Version, "work", "Restart the finished run without a submitted deliverable")
			next = mustStatus(t, next, err)
			if n := nodeState(t, next, "work"); n.Round != 3 || n.RunID != "" {
				t.Fatalf("finished run with missing delivery cannot be reworked: %+v", n)
			}
		})
	}
}

func TestAdditionalQueuedReworkKeepsStopReceiptAndReasons(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f, o, _, x, primary := setupPlanUpdate(t)
	ctx := context.Background()
	ws, id, user := uid(f.ws), f.document, uid(f.user)
	s, err := o.Status(ctx, ws, id)
	s = mustStatus(t, s, err)
	s, err = o.QueueWorkflowRework(ctx, ws, id, user, s.Version, "work", "First correction")
	s = mustStatus(t, s, err)
	if err = o.advancePlanUpdate(ctx, ws, id); err != nil {
		t.Fatal(err)
	}
	get := func() (db.SeeyonWorkflowOperation, workflowPlanUpdate) {
		t.Helper()
		row, p, pending, err := pendingPlanUpdate(ctx, f.q, ws, id)
		if err != nil || !pending {
			t.Fatalf("missing queued rework: %v", err)
		}
		return row, p
	}
	row, first := get()
	n := nodeState(t, s, "work")
	if len(n.PendingReworkRequests) != 1 || !containsString(n.AllowedActions, OperationRework) || n.ReworkPendingDelivery {
		t.Fatalf("wrong stop-pending projection: %+v", n)
	}
	s, err = o.Rework(WithNodeCommandObservation(ctx, n.Round, n.DispatchEpoch), ws, id, user, s.Version, "work", "Additional correction")
	s = mustStatus(t, s, err)
	if err = o.recordPlanUpdateStopError(ctx, row, Fail(503, "workflow_executor_unavailable")); err != nil {
		t.Fatal(err)
	}
	last, updated := get()
	if last.OperationKey != row.OperationKey || first.StopRetryAt == nil || updated.StopRetryAt == nil || !first.StopRetryAt.Equal(*updated.StopRetryAt) || len(updated.ReworkReasons["work"]) != 2 {
		t.Fatalf("queued request lost its stop or latest notes: %+v", updated)
	}
	if got := f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='rework' AND payload->>'amendment'='true'", id); got != 1 {
		t.Fatalf("amendment receipts=%d", got)
	}
	if got := f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='rework' AND payload->>'amendment' IS DISTINCT FROM 'true'", id); got != 1 {
		t.Fatalf("initial rework receipt count=%d", got)
	}
	if err = o.advancePlanUpdate(ctx, ws, id); err != nil {
		t.Fatal(err)
	}
	if len(x.cancelled) != 1 {
		t.Fatalf("duplicate stops: %+v", x.cancelled)
	}
	f.Exec(t, "UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1", primary)
	if err = o.advancePlanUpdate(ctx, ws, id); err != nil {
		t.Fatal(err)
	}
	s, err = o.Status(ctx, ws, id)
	s = mustStatus(t, s, err)
	n = nodeState(t, s, "work")
	if n.Round != 2 || len(n.PendingReworkRequests) != 0 || !n.ReworkPendingDelivery || !containsString(n.ReworkRequests, "Additional correction") {
		t.Fatalf("new round lost stop-wait additions: %+v", n)
	}
}
