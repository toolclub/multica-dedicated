package workflows

import (
	"context"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestOrchestrationHTTPAllowsActiveCollaboratorsAndKeepsActiveBinding(t *testing.T) {
	f, o, id, _, executor := setupOrchestration(t)
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, executor)
	status, err := o.Status(context.Background(), uid(f.ws), uid(id))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := f.q.SeeyonGetWorkflow(context.Background(), db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(id)})
	if err != nil {
		t.Fatal(err)
	}
	runtime := f.Runtime(t, "Workflow API runtime")
	agent := f.Agent(t, "Workflow coordinator", runtime)
	f.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", str(doc.IssueID), agent)
	task := f.Task(t, agent, testutil.Cols{"issue_id": str(doc.IssueID), "runtime_id": runtime, "originator_user_id": f.user, "accountable_user_id": f.user, "status": "running"})
	path := "/references/" + id + "/execution"
	f.request(t, "GET", path, nil, 200, "X-Actor-Source", "task_token", "X-Agent-ID", agent, "X-Task-ID", task)
	f.request(t, "POST", path+"/confirm", map[string]any{"plan_hash": status.PlanHash}, 200, "X-Actor-Source", "task_token", "X-Agent-ID", agent, "X-Task-ID", task)
	if f.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", id) != 1 {
		t.Fatal("active Agent confirmation did not establish execution")
	}
	f.request(t, "POST", path+"/confirm", map[string]any{"plan_hash": "outdated"}, 409)
	f.request(t, "POST", path+"/confirm", map[string]any{"plan_hash": status.PlanHash}, 200)
	otherAgent := f.Agent(t, "Mentioned worker", runtime)
	otherTask := f.Task(t, otherAgent, testutil.Cols{"issue_id": str(doc.IssueID), "runtime_id": runtime, "originator_user_id": f.user, "accountable_user_id": f.user, "status": "running"})
	f.request(t, "POST", path+"/reconcile", map[string]any{}, 200, "X-Actor-Source", "task_token", "X-Agent-ID", otherAgent, "X-Task-ID", otherTask)
	deleted := f.request(t, "DELETE", "/references/"+id+"?version="+strconv.Itoa(int(doc.Version)), nil, 409)
	detached := f.request(t, "POST", "/references/"+id+"/detach", map[string]any{"version": doc.Version, "issue_id": str(doc.IssueID)}, 409)
	if deleted["code"] != "workflow_managed_reference_bound" || detached["code"] != "workflow_managed_reference_bound" {
		t.Fatalf("wrong binding guards: %v / %v", deleted, detached)
	}
	f.Exec(t, "UPDATE seeyon_workflow_node SET round=3,state='running',dispatched_issue_revision=1 WHERE document_id=$1 AND node_id='a'", id)
	current, err := o.Status(context.Background(), uid(f.ws), uid(id))
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"version": current.Version, "node_id": "a", "reason": "The third delivery still needs a correction"}
	f.request(t, "POST", path+"/rework", body, 200, "X-Actor-Source", "task_token", "X-Agent-ID", agent, "X-Task-ID", task)
	f.request(t, "POST", path+"/rework", body, 200)
	after, err := o.Status(context.Background(), uid(f.ws), uid(id))
	if err != nil || nodeState(t, after, "a").Round != 4 {
		t.Fatalf("same request opened another round: %+v %v", after, err)
	}
	verified := f.request(t, "GET", path+"?verification=1", nil, 200, "X-Actor-Source", "task_token", "X-Agent-ID", agent, "X-Task-ID", task)
	receipts, ok := verified["receipts"].([]any)
	if !ok || len(receipts) != 1 || verified["task_id"] != task || verified["reference_id"] != id || receipts[0].(map[string]any)["kind"] != "rework" || verified["issue_facts"] != nil {
		t.Fatalf("incorrect task receipt: %v", verified)
	}
	another := f.request(t, "GET", path+"?verification=1&task_id="+task, nil, 200, "X-Actor-Source", "task_token", "X-Agent-ID", otherAgent, "X-Task-ID", otherTask)
	if another["task_id"] != otherTask || another["receipts"] != nil {
		t.Fatalf("receipt leaked to another task: %v", another)
	}
}
