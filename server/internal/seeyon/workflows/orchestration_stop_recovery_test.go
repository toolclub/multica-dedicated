package workflows

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestStoppedWorkflowRunHasVisibleAuditedRecovery(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f, o, g, x, primary := setupPlanUpdate(t)
	ctx := context.Background()
	ws := uid(f.ws)
	f.Exec(t, "UPDATE agent_task_queue SET dispatched_at=now()-interval '1 hour' WHERE id=$1", primary)
	task, err := f.q.GetAgentTask(ctx, primary)
	if err != nil {
		t.Fatal(err)
	}
	f.InsertNoID(t, "seeyon_execution_lease", testutil.Cols{"task_id": str(primary), "workspace_id": f.ws, "runtime_id": str(task.RuntimeID), "dispatched_at": task.DispatchedAt.Time, "expires_at": time.Now().Add(-time.Hour), "state": "stop_pending"}, "task_id=$1", primary)
	g.Nodes[0].Description = "Use the corrected delivery input"
	applyPlanUpdate(t, f, g)
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET completed_at=now()-interval '2 days' WHERE id=$1", primary)
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatal(err)
	}
	if len(x.cancelled) != 1 {
		t.Fatal("cancellation notifications formed a coordination wakeup loop")
	}
	if _, err := f.q.SeeyonRetryWorkflowStopRequests(ctx, db.SeeyonRetryWorkflowStopRequestsParams{WorkspaceID: ws, DocumentID: f.document}); err != nil {
		t.Fatal(err)
	}
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatal(err)
	}
	if len(x.cancelled) != 2 {
		t.Fatalf("missing receipt did not retry the stop request: %v", x.cancelled)
	}
	status, err := o.Status(ctx, ws, f.document)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.WaitingRuns) != 1 || status.WaitingRuns[0].TaskID != str(primary) || !status.WaitingRuns[0].CanConfirmStopped || status.WaitingRuns[0].RuntimeID == "" || status.WaitingRuns[0].IssueIdentifier == "" {
		t.Fatalf("waiting run is not actionable: %+v", status.WaitingRuns)
	}
	old, err := f.q.GetAgentTask(ctx, primary)
	if err != nil || old.LdapStopAckAt.Valid {
		t.Fatal("elapsed time fabricated a stopped process")
	}
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, x)
	input := map[string]any{"version": 1, "confirmed_stops": []WorkflowConfirmedStop{{TaskID: str(primary), DispatchedAt: status.WaitingRuns[0].DispatchedAt}}}
	// A stale execution version must not make this exact stop confirmation fail.
	f.request(t, "POST", "/references/"+str(f.document)+"/execution/reconcile", input, 200)
	f.request(t, "POST", "/references/"+str(f.document)+"/execution/reconcile", input, 200)
	if f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='stop_confirmation' AND state='completed' AND payload->>'method'='operator_confirmed_stopped' AND payload->>'actor_type'='member'", f.document) != 1 {
		t.Fatal("operator attestation was lost, duplicated or misattributed")
	}
	if f.Count(t, "SELECT count(*) FROM seeyon_execution_lease WHERE task_id=$1 AND state='stopped'", primary) != 1 {
		t.Fatal("native lease conflict did not settle")
	}
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatal(err)
	}
	after, err := o.Status(ctx, ws, f.document)
	if err != nil || after.PlanUpdatePending || nodeState(t, after, "work").Round != 2 || len(after.WaitingRuns) != 0 {
		t.Fatalf("recovery did not resume: %+v %v", after, err)
	}
}

func TestOperatorStopConfirmationNeverAcknowledgesAnotherDispatch(t *testing.T) {
	for _, scenario := range []string{"running", "wrong timestamp", "different workspace", "not pending", "foreign task"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("AUTH_PROVIDER", "ldap")
			f, o, g, _, primary := setupPlanUpdate(t)
			ctx := context.Background()
			ws := uid(f.ws)
			f.Exec(t, "UPDATE agent_task_queue SET dispatched_at=now() WHERE id=$1", primary)
			task, err := f.q.GetAgentTask(ctx, primary)
			if err != nil {
				t.Fatal(err)
			}
			g.Nodes[0].Description = "Changed input"
			applyPlanUpdate(t, f, g)
			if scenario != "running" {
				if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
					t.Fatal(err)
				}
			}
			item := WorkflowConfirmedStop{TaskID: str(primary), DispatchedAt: task.DispatchedAt.Time.UTC().Format(time.RFC3339Nano)}
			switch scenario {
			case "wrong timestamp":
				item.DispatchedAt = task.DispatchedAt.Time.Add(-time.Second).UTC().Format(time.RFC3339Nano)
			case "different workspace":
				ws = uid("00000000-0000-0000-0000-000000000001")
			case "not pending":
				f.Exec(t, "UPDATE seeyon_workflow_operation SET state='completed' WHERE document_id=$1 AND kind='replan'", f.document)
			case "foreign task":
				item.TaskID = f.Task(t, str(f.agent), testutil.Cols{"status": "cancelled", "runtime_id": str(f.runtime), "dispatched_at": task.DispatchedAt.Time})
			}
			if err := o.ConfirmStoppedRuns(ctx, ws, f.document, uid(f.user), []WorkflowConfirmedStop{item}); err != nil {
				t.Fatalf("stale stop did not remain idempotent: %v", err)
			}
			current, err := f.q.GetAgentTask(ctx, uid(item.TaskID))
			if err != nil || current.LdapStopAckAt.Valid {
				t.Fatalf("unmatched dispatch acknowledged: %+v %v", current, err)
			}
			if f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='stop_confirmation'", f.document) != 0 {
				t.Fatal("unmatched receipt was audited as accepted")
			}
		})
	}
}

func TestAgentStopConfirmationRetainsAgentProvenance(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f, o, g, x, primary := setupPlanUpdate(t)
	ctx := context.Background()
	ws := uid(f.ws)
	f.Exec(t, "UPDATE agent_task_queue SET dispatched_at=now() WHERE id=$1", primary)
	g.Nodes[0].Description = "Changed input"
	applyPlanUpdate(t, f, g)
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatal(err)
	}
	state, err := o.Status(ctx, ws, f.document)
	if err != nil {
		t.Fatal(err)
	}
	doc := mustWorkflow(t, f.q, f.ws, f.document)
	source := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(doc.IssueID), "runtime_id": str(f.runtime), "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, x)
	f.request(t, "POST", "/references/"+str(f.document)+"/execution/reconcile", map[string]any{"confirmed_stops": []WorkflowConfirmedStop{{TaskID: str(primary), DispatchedAt: state.WaitingRuns[0].DispatchedAt}}}, 200, "X-Actor-Source", "task_token", "X-Agent-ID", str(f.agent), "X-Task-ID", source)
	rows, err := f.q.SeeyonListWorkflowOperations(ctx, db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Kind == "stop_confirmation" {
			var audit map[string]any
			if err := json.Unmarshal(row.Payload, &audit); err != nil {
				t.Fatal(err)
			}
			if audit["actor_type"] != "agent" || audit["actor_id"] != str(f.agent) || audit["source_task_id"] != source {
				t.Fatalf("wrong actor: %+v", audit)
			}
			return
		}
	}
	t.Fatal("missing stop confirmation audit")
}
