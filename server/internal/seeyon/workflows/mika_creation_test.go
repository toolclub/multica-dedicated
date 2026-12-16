package workflows

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestMikaCreatesChatCanvasAndPresentsItsFirstProposal(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	rt := f.Runtime(t, "Mika runtime")
	operator := f.User(t, "Runtime operator", "mika-runtime-"+f.ws+"@test.invalid")
	f.Member(t, f.ws, operator, "member")
	agent := f.Agent(t, "Renamed Chief", rt, testutil.Cols{"system_key": "mika", "owner_id": operator})
	chat := f.ChatSession(t, agent)
	task := f.Task(t, agent, testutil.Cols{"status": "running", "runtime_id": rt, "workspace_id": f.ws, "chat_session_id": chat, "originator_user_id": f.user, "accountable_user_id": f.user})
	headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent, "X-User-ID", operator}
	request := "Create the release workflow and verify the tax totals"
	f.Insert(t, "chat_message", testutil.Cols{"task_id": task, "chat_session_id": chat, "role": "user", "content": request})

	// A previous plan in this chat has its own goal. It must not enter this handoff.
	otherPlan := f.request(t, "POST", "/references", map[string]any{"name": "Earlier", "graph": f.graph()}, 201)
	prior := f.Task(t, agent, testutil.Cols{"workspace_id": f.ws, "runtime_id": rt, "chat_session_id": chat, "status": "completed"})
	f.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{"task_id": prior, "workspace_id": f.ws, "proposal_document_id": otherPlan["id"], "revision": 0, "text": ""}, "task_id=$1", prior)
	f.Insert(t, "chat_message", testutil.Cols{"task_id": prior, "chat_session_id": chat, "role": "user", "content": "Unrelated earlier goal"})
	ctx := context.Background()
	// An ordinary turn starts without a selected workflow.
	if _, err := f.q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{TaskID: uid(task), WorkspaceID: uid(f.ws)}); err != nil {
		t.Fatal(err)
	}

	body := map[string]any{"name": "Delivery", "graph": f.graph(), "project_id": f.project}
	// Race a CLI retry before either request has received its id.
	results := make(chan int, 2)
	for range 2 {
		go func() {
			req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/seeyon/workflows/references", body), headers...)
			w := httptest.NewRecorder()
			f.router.ServeHTTP(w, req)
			results <- w.Code
		}()
	}
	counts := map[int]int{}
	for range 2 {
		counts[<-results]++
	}
	if counts[201] != 1 || counts[200] != 1 {
		t.Fatalf("concurrent create statuses: %v", counts)
	}
	d := f.request(t, "POST", "/references", map[string]any{"name": "Replacement", "graph": EmptyGraph(), "project_id": f.project}, 200, headers...)
	if d["existing"] != true || d["chat_session_id"] != chat || d["owner_id"] != f.user || d["name"] != "Delivery" || d["version"] != float64(1) {
		t.Fatalf("replay replaced or detached draft: %v", d)
	}
	id := d["id"].(string)
	if ref := f.request(t, "GET", "/completion-proposal", nil, 200, headers...)["reference_id"]; ref != "" {
		t.Fatalf("draft or prior chat plan triggered verification: %v", ref)
	}
	d = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(d)}, 200, headers...)
	if ref := f.request(t, "GET", "/completion-proposal", nil, 200, headers...)["reference_id"]; ref != id {
		t.Fatalf("did not expose this task’s applied reference: %v", ref)
	}
	proposal, ok := d["proposal_for_chat_reply"].(string)
	if d["execution_state"] != "unconfirmed" {
		t.Fatal("apply reply did not distinguish a saved revision from an execution", d["execution_state"])
	}
	if !ok || proposal != "```mermaid\n"+RenderMermaid(f.graph())+"```" {
		t.Fatal("missing canonical review diagram", proposal)
	}
	s, err := f.q.SeeyonGetWorkflowTaskSnapshot(ctx, uid(task))
	if err != nil || s.DocumentID.Valid || s.Revision != 0 || s.Text != "" || str(s.ProposalDocumentID) != id || !s.ProposalRevision.Valid {
		t.Fatalf("input/output snapshots: %+v err=%v", s, err)
	}
	if f.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", id) != 0 {
		t.Fatal("applying a proposal started execution")
	}
	document, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(id)})
	if err != nil {
		t.Fatal(err)
	}
	direct, err := captureRequestContext(WithOperationActor(ctx, "agent", uid(agent), uid(task)), f.q, document, Graph{})
	if err != nil || !strings.Contains(direct, request) || strings.Contains(direct, "Unrelated earlier goal") {
		t.Fatalf("direct start lost the current request before the first assistant reply: %q, %v", direct, err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
	msg := f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "task_id": task, "role": "assistant", "content": proposal})
	if f.request(t, "GET", "/references/"+id, nil, 200)["proposal_ready"] != true {
		t.Fatal("first-turn proposal cannot be confirmed")
	}
	current := f.Task(t, agent, testutil.Cols{"runtime_id": rt, "workspace_id": f.ws, "chat_session_id": chat, "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
	args := db.SeeyonWorkflowProposalStillLatestParams{MessageID: uid(msg), ChatSessionID: uid(chat), DocumentID: uid(id), PlanHash: s.ProposalPlanHash, CurrentTaskID: uid(current)}
	if ok, e := f.q.SeeyonWorkflowProposalStillLatest(ctx, args); e != nil || !ok {
		t.Fatal("fresh human confirmation cannot find proposal", e)
	}
	args.DocumentID = uid(f.project)
	if ok, e := f.q.SeeyonWorkflowProposalStillLatest(ctx, args); e != nil || ok {
		t.Fatal("proposal authorized a different document with matching hash", e)
	}
	proof := ConversationConfirmation{DocumentID: uid(id), ChatID: uid(chat), UserID: uid(f.user), ProposalMessageID: uid(msg), PlanHash: s.ProposalPlanHash.String}
	send := WithConversationConfirmation(WithSelection(ctx, id, int32(d["active_revision"].(float64)), f.user), proof)
	if err := Capture(send, f.q, uid(f.ws), uid(f.user), uid(chat), pgtype.UUID{}, uid(current)); err != nil {
		t.Fatal(err)
	}
	message := f.Insert(t, "chat_message", testutil.Cols{"task_id": current, "chat_session_id": chat, "role": "user", "content": "按刚才这个安排开始吧"})
	o := Orchestrator{Q: f.q, TX: f.Pool}
	checker := func(_ context.Context, user pgtype.UUID, doc db.SeeyonWorkflowDocument, consent bool) error {
		if user != uid(f.user) || doc.ID != uid(id) || consent {
			t.Fatal("wrong authority or document")
		}
		return nil
	}
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_operation", "seeyon_workflow_node", "seeyon_workflow_execution"} {
			f.Exec(t, "DELETE FROM "+table+" WHERE workspace_id=$1 AND document_id=$2", f.ws, id)
		}
	})
	status, err := o.ConfirmMessage(ctx, uid(f.ws), uid(id), uid(current), message, proof.PlanHash, checker)
	if err != nil || status.State != ExecutionActive {
		t.Fatalf("confirmation did not start the first-turn plan: %v / %v", status.State, err)
	}
	ex, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: uid(id)})
	if err != nil || !strings.Contains(ex.RequestContext, request) || !strings.Contains(ex.RequestContext, proposal) || strings.Contains(ex.RequestContext, "Unrelated earlier goal") {
		t.Fatalf("wrong execution handoff: %q / %v", ex.RequestContext, err)
	}
	f.request(t, "POST", "/references", body, 403, headers...)
}

func TestMikaCreateKeepsTaskAndTemplateBoundaries(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	rt := f.Runtime(t, "Public runtime")
	mika := f.Agent(t, "Chief", rt, testutil.Cols{"system_key": "mika"})
	native := f.Agent(t, "Mika", rt)
	issue := f.Issue(t, "Current issue")
	h := func(a string) []string {
		task := f.Task(t, a, testutil.Cols{"runtime_id": rt, "workspace_id": f.ws, "issue_id": issue, "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
		return []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", a}
	}
	body := map[string]any{"name": "Draft", "graph": f.graph()}
	headers := h(mika)
	otherWS := f.Workspace(t, "Other workspace", "other-"+f.ws)
	f.Member(t, otherWS, f.user, "owner")
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200, "X-Test-Workspace", otherWS)
	f.Cleanup(t, "DELETE FROM seeyon_workflow_config WHERE workspace_id=$1", otherWS)
	crossHeaders := append(append([]string{}, headers...), "X-Test-Workspace", otherWS)
	if r := f.request(t, "POST", "/references", body, 403, crossHeaders...); r["code"] != "workflow_task_context_required" {
		t.Fatal("wrong cross-workspace denial", r)
	}
	sharedMika := f.Agent(t, "Shared chief", rt, testutil.Cols{"system_key": "mika", "workspace_id": otherWS})
	f.Insert(t, "agent_workspace_share", testutil.Cols{"agent_id": sharedMika, "workspace_id": f.ws, "created_by": f.user})
	sharedChat := f.ChatSession(t, sharedMika)
	sharedTask := f.Task(t, sharedMika, testutil.Cols{"workspace_id": f.ws, "runtime_id": rt, "chat_session_id": sharedChat, "originator_user_id": f.user, "accountable_user_id": f.user, "status": "running"})
	sharedHeaders := []string{"X-Actor-Source", "task_token", "X-Task-ID", sharedTask, "X-Agent-ID", sharedMika}
	sharedRef := f.request(t, "POST", "/references", map[string]any{"name": "Shared plan", "project_id": f.project, "graph": f.graph()}, 201, sharedHeaders...)
	f.request(t, "POST", "/references/"+sharedRef["id"].(string)+"/apply", map[string]any{"version": version(sharedRef)}, 200, sharedHeaders...)
	sharedTemplate := f.request(t, "POST", "/templates", map[string]any{"name": "Reusable shared plan", "graph": f.graph()}, 201, sharedHeaders...)
	f.request(t, "POST", "/templates/"+sharedTemplate["id"].(string)+"/publish", map[string]any{"version": version(sharedTemplate)}, 200, sharedHeaders...)
	f.Exec(t, "UPDATE agent_workspace_share SET status='rejected' WHERE agent_id=$1 AND workspace_id=$2", sharedMika, f.ws)
	f.request(t, "POST", "/templates", body, 403, sharedHeaders...)
	f.request(t, "POST", "/references", body, 403, h(native)...)
	f.request(t, "POST", "/references", map[string]any{"name": "Cross binding", "issue_id": f.Issue(t, "Other issue")}, 403, headers...)
	d := f.request(t, "POST", "/references", map[string]any{"name": "Draft", "graph": f.graph(), "project_id": ""}, 201, headers...)
	if d["issue_id"] != issue || d["project_id"] != f.project || d["project_locked"] != true {
		t.Fatal("issue project not inherited", d)
	}
	body["project_id"] = f.Project(t, "Other project")
	f.request(t, "POST", "/references", body, 422, headers...)
	delete(body, "project_id")
	incomplete := f.graph()
	incomplete.Nodes[0].Description = ""
	f.request(t, "POST", "/templates", map[string]any{"name": "Draft to finish in Settings", "graph": incomplete}, 201, headers...)
	template := f.request(t, "POST", "/templates", body, 201, headers...)
	if template["published"] == true || template["issue_id"] != nil || template["chat_session_id"] != nil {
		t.Fatalf("template escaped draft scope: %v", template)
	}
	retry := f.request(t, "POST", "/templates", body, 200, headers...)
	if retry["id"] != template["id"] || retry["existing"] != true {
		t.Fatal("duplicate template")
	}
	if _, leaked := retry["graph"]; leaked {
		t.Fatal("retry disclosed an existing template")
	}
	other := f.request(t, "POST", "/templates", map[string]any{"name": "Only in Settings", "graph": f.graph()}, 201)
	changedGraph := f.graph()
	changedGraph.Nodes[0].Description = "Implement a different scenario"
	collision := f.request(t, "POST", "/templates", map[string]any{"name": "Only in Settings", "graph": changedGraph}, 409, headers...)
	if collision["code"] != "workflow_template_name_conflict" || collision["id"] == other["id"] {
		t.Fatal("leaked an unrelated template", collision)
	}
	child := f.Issue(t, "Child", testutil.Cols{"parent_issue_id": issue})
	childTask := f.Task(t, mika, testutil.Cols{"runtime_id": rt, "workspace_id": f.ws, "issue_id": child, "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
	refused := f.request(t, "POST", "/references", body, 409, "X-Actor-Source", "task_token", "X-Agent-ID", mika, "X-Task-ID", childTask)
	if refused["code"] != "workflow_inherited_reference" {
		t.Fatal("child shadowed its inherited workflow", refused)
	}
	path := "/templates/" + template["id"].(string)
	published := f.request(t, "POST", path+"/publish", map[string]any{"version": version(template)}, 200, headers...)
	got := f.request(t, "GET", path, nil, 200, headers...)
	if got["published"] != true || got["active_revision"] == nil || got["active_revision"] != published["active_revision"] {
		t.Fatalf("published template cannot be read back: %v", got)
	}
	req := testutil.WithHeaders(testutil.JSONRequest("GET", "/api/seeyon/workflows/templates?published=true", nil), headers...)
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	var choices []struct {
		ID, Name string
		Revision int `json:"active_revision"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &choices); err != nil || w.Code != 200 || len(choices) != 2 {
		t.Fatalf("published template choices: HTTP %d, %v", w.Code, err)
	}
	newChat := f.ChatSession(t, mika)
	newTask := f.Task(t, mika, testutil.Cols{"runtime_id": rt, "workspace_id": f.ws, "chat_session_id": newChat, "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
	instance := f.request(t, "POST", "/references", map[string]any{"template_id": template["id"], "template_revision": got["active_revision"], "project_id": f.project}, 201, "X-Actor-Source", "task_token", "X-Task-ID", newTask, "X-Agent-ID", mika)
	if instance["source_template_id"] != template["id"] || instance["source_template_revision"] != got["active_revision"] || instance["chat_session_id"] != newChat {
		t.Fatal("lost selected template or chat binding", instance)
	}
	next := f.request(t, "PATCH", path, map[string]any{"version": version(got), "graph": changedGraph}, 200, headers...)
	republished := f.request(t, "POST", path+"/publish", map[string]any{"version": version(next)}, 200, headers...)
	// A later turn in the same chat must not mistake reuse of the first
	// reference for a successful launch of another template revision.
	later := f.Task(t, mika, testutil.Cols{"runtime_id": rt, "workspace_id": f.ws, "chat_session_id": newChat, "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
	for _, revision := range []any{got["active_revision"], republished["active_revision"], nil} {
		request := map[string]any{"template_id": template["id"], "project_id": f.project}
		if revision != nil {
			request["template_revision"] = revision
		}
		receipt := f.request(t, "POST", "/references", request, 200, "X-Actor-Source", "task_token", "X-Task-ID", later, "X-Agent-ID", mika)
		if receipt["existing"] != true || receipt["id"] != instance["id"] || receipt["source_template_revision"] != got["active_revision"] {
			t.Fatal("a later request replaced the original instance", receipt)
		}
		match := revision == got["active_revision"]
		if receipt["template_match"] != match || (!match && (receipt["requested_template_id"] != template["id"] || receipt["requested_template_revision"] != republished["active_revision"] || receipt["next_action"] == nil)) {
			t.Fatal("request and actual template revision must be distinguishable", receipt)
		}
	}
	f.request(t, "GET", path, nil, 404, h(native)...)
	f.request(t, "POST", path+"/unpublish", map[string]any{"version": version(next)}, 404, headers...)
}
