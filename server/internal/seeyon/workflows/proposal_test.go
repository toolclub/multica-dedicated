package workflows

import (
	"bytes"
	"context"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestProposalTracksPlanAppliedDuringCoordinatorRun(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtime := f.Runtime(t, "Proposal runtime")
	agent := f.Agent(t, "Coordinator", runtime)
	chat := f.ChatSession(t, agent)
	g := f.graph()
	doc := f.request(t, "POST", "/references", map[string]any{"name": "Retained plan", "graph": g, "chat_session_id": chat}, 201)
	id := doc["id"].(string)
	doc = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(doc)}, 200)
	inputRevision := int32(doc["active_revision"].(float64))
	task := f.Task(t, agent, testutil.Cols{"chat_session_id": chat, "runtime_id": runtime, "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user, "initiator_user_id": f.user})
	ctx := WithSelection(context.Background(), id, inputRevision, f.user)
	if err := Capture(ctx, f.q, uid(f.ws), uid(f.user), uid(chat), pgtype.UUID{}, uid(task)); err != nil {
		t.Fatal(err)
	}
	headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent}
	g.Description = "Concrete delivery requested in this conversation"
	doc = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(doc), "graph": g}, 200, headers...)
	doc = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(doc)}, 200, headers...)
	f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
	f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "task_id": task, "role": "assistant", "content": "Proposed plan\n```mermaid\nflowchart LR\nn0-->n1\n```"})
	doc = f.request(t, "GET", "/references/"+id, nil, 200)
	if doc["proposal_ready"] != true {
		t.Fatal("completed proposal was lost because the coordinator applied a newer revision within its run")
	}
	snapshot, err := f.q.SeeyonGetWorkflowTaskSnapshot(ctx, uid(task))
	if err != nil || snapshot.Revision != inputRevision {
		t.Fatalf("original input snapshot changed: %+v / %v", snapshot, err)
	}
	refused := f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(doc)}, 403, headers...)
	if refused["code"] != "workflow_task_context_required" {
		t.Fatalf("completed task changed its proposal: %v", refused)
	}
	// Reapplying identical content must not revoke a displayed proposal.
	doc = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(doc)}, 200)
	if doc["proposal_ready"] != true {
		t.Fatal("identical reapplication invalidated the proposal")
	}
	// A genuinely changed scope requires a new proposal or explicit canvas review.
	g.Description = "Different delivery"
	doc = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(doc), "graph": g}, 200)
	doc = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(doc)}, 200)
	if doc["proposal_ready"] == true {
		t.Fatal("a stale proposal authorized a changed delivery")
	}
}

func TestManualConfirmationPreservesLegacyEditedChatPlan(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtime := f.Runtime(t, "Legacy runtime")
	agent := f.Agent(t, "Coordinator", runtime)
	chat := f.ChatSession(t, agent)
	g := f.graph()
	g.Description = "Preserve the user's existing delivery scope and edited plan"
	doc := f.request(t, "POST", "/references", map[string]any{"name": "Already edited", "graph": g, "chat_session_id": chat}, 201)
	id := uid(doc["id"].(string))
	doc = f.request(t, "POST", "/references/"+str(id)+"/apply", map[string]any{"version": version(doc)}, 200)
	before, err := f.q.SeeyonGetWorkflow(context.Background(), db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: id})
	if err != nil {
		t.Fatal(err)
	}
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, nil)
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_node", "seeyon_workflow_execution"} {
			f.Exec(t, "DELETE FROM "+table+" WHERE workspace_id=$1 AND document_id=$2", f.ws, id)
		}
	})
	for range 2 {
		f.request(t, "POST", "/references/"+str(id)+"/execution/confirm", map[string]any{"plan_hash": doc["active_plan_hash"]}, 200)
	}
	after, err := f.q.SeeyonGetWorkflow(context.Background(), db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before.Graph, after.Graph) || before.Name != after.Name || before.ProjectID != after.ProjectID || before.Version != after.Version || before.ActiveRevision != after.ActiveRevision {
		t.Fatal("manual confirmation rewrote the user's existing plan")
	}
	if f.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE workspace_id=$1 AND document_id=$2", f.ws, id) != 1 || f.Count(t, "SELECT count(*) FROM seeyon_workflow_node WHERE workspace_id=$1 AND document_id=$2", f.ws, id) != len(g.Nodes) {
		t.Fatal("repeated confirmation duplicated execution or nodes")
	}
}
