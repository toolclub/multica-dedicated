package workflows

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"strings"
	"testing"
)

func TestWorkflowPrivateProjectRequiresMembershipForReferencesLibraryAndFacts(t *testing.T) {
	f := setupManagedGuard(t)
	f.Exec(t, "UPDATE project SET visibility='private' WHERE id=$1", f.project)
	path := "/references/" + str(f.document)
	f.request(t, "GET", path, nil, 404)
	library := f.request(t, "GET", "/library", nil, 200)
	if len(library["items"].([]any)) != 0 {
		t.Fatalf("private project in library: %+v", library)
	}
	facts := func() []db.SeeyonWorkflowIssueFactsRow {
		req := testutil.JSONRequest("POST", "/api/seeyon/workflows/issue-facts", map[string]any{"issue_ids": []string{str(f.issue)}})
		var out []db.SeeyonWorkflowIssueFactsRow
		testutil.Call(t, f.router.ServeHTTP, req).Want(200).JSON(&out)
		return out
	}
	if got := facts(); len(got) != 0 {
		t.Fatalf("hidden facts: %+v", got)
	}
	f.InsertNoID(t, "project_member", testutil.Cols{"workspace_id": f.ws, "project_id": f.project, "user_id": f.user}, "project_id=$1 AND user_id=$2", f.project, f.user)
	f.request(t, "GET", path, nil, 200)
	if got := facts(); len(got) != 1 || got[0].ID != f.issue {
		t.Fatalf("visible facts: %+v", got)
	}
	library = f.request(t, "GET", "/library", nil, 200)
	if len(library["items"].([]any)) != 1 {
		t.Fatalf("missing project in library: %+v", library)
	}
}

func TestWorkflowProjectIsInheritedAndLocksAtParentBinding(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	project := f.Project(t, "Delivery")
	other := f.Project(t, "Other")
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Plan", "graph": f.graph(), "project_id": project}, 201)
	id := ref["id"].(string)
	ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	ref = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "project_id": other}, 200)
	if ref["active_revision"] != nil {
		t.Fatal("changing project kept an old applied proposal")
	}
	ref = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "project_id": project}, 200)
	ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	selected := WithSelection(ctx, id, int32(ref["active_revision"].(float64)), f.user)
	resolved, err := IssueProject(selected, f.q, uid(f.ws), pgtype.UUID{}, pgtype.UUID{}, pgtype.UUID{})
	if err != nil || resolved != uid(project) {
		t.Fatalf("project inheritance: %v %v", resolved, err)
	}
	if _, err := IssueProject(selected, f.q, uid(f.ws), pgtype.UUID{}, pgtype.UUID{}, uid(other)); err == nil {
		t.Fatal("mismatched parent project accepted")
	}
	parent := f.Issue(t, "Parent", testutil.Cols{"project_id": project})
	ref = f.request(t, "POST", "/references/"+id+"/bind", map[string]any{"version": version(ref), "issue_id": parent}, 200)
	if ref["project_locked"] != true {
		t.Fatal("project not locked")
	}
	f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "project_id": other}, 409)
	ref = f.request(t, "POST", "/references/"+id+"/detach", map[string]any{"version": version(ref), "issue_id": parent}, 200)
	f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "project_id": other}, 409)
}

func TestWorkflowHandoffWaitsForExecutionAndStopReceipt(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	t.Setenv("AUTH_PROVIDER", "ldap")
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	project := f.Project(t, "Locked")
	parent := f.Issue(t, "Parent", testutil.Cols{"project_id": project})
	f.request(t, "POST", "/references", map[string]any{"name": "Plan", "graph": f.graph(), "issue_id": parent, "project_id": project}, 201)
	runtime := f.Runtime(t, "Runtime")
	agent := f.Agent(t, "Worker", runtime)
	child := f.Issue(t, "Child", testutil.Cols{"parent_issue_id": parent, "project_id": project, "assignee_type": "agent", "assignee_id": agent})
	task := f.Task(t, agent, testutil.Cols{"issue_id": child, "runtime_id": runtime, "status": "running"})
	params := db.UpdateIssueParams{ID: uid(child), ProjectID: uid(project), AssigneeType: pgtype.Text{String: "member", Valid: true}, AssigneeID: uid(f.user)}
	if err := GuardIssueUpdate(ctx, f.q, params); err == nil || !strings.Contains(err.Error(), "unsettled") {
		t.Fatalf("running handoff not blocked: %v", err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='cancelled',started_at=now(),completed_at=now() WHERE id=$1", task)
	if err := GuardIssueUpdate(ctx, f.q, params); err == nil {
		t.Fatal("missing stop receipt accepted")
	}
	f.Exec(t, "UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1", task)
	if err := GuardIssueUpdate(ctx, f.q, params); err != nil {
		t.Fatal(err)
	}
	params.ProjectID = pgtype.UUID{}
	if err := GuardIssueUpdate(ctx, f.q, params); err == nil || !strings.Contains(err.Error(), "project_locked") {
		t.Fatalf("project unlock allowed: %v", err)
	}
	if _, err := f.q.GetAgentTask(ctx, uid(task)); err != nil {
		t.Fatal("execution history lost", err)
	}
}

func TestLiveWorkflowFactsFollowRealIssueState(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	issue := f.Issue(t, "Round one", testutil.Cols{"status": "done"})
	g := f.graph()
	g.Nodes[0].IssueID = issue
	facts, err := IssueFacts(ctx, f.q, uid(f.ws), g)
	if err != nil || len(facts) != 1 || facts[0].Status != "done" {
		t.Fatalf("facts: %+v %v", facts, err)
	}
	f.Exec(t, "UPDATE issue SET status='in_progress' WHERE id=$1", issue)
	facts, err = IssueFacts(ctx, f.q, uid(f.ws), g)
	if err != nil || facts[0].Status != "in_progress" {
		t.Fatalf("stale rework state: %+v %v", facts, err)
	}
}

func TestConfirmationActionOnlyFollowsCurrentCompletedProposal(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtime := f.Runtime(t, "Runtime")
	agent := f.Agent(t, "Mika", runtime)
	chat := f.ChatSession(t, agent)
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Plan", "graph": f.graph(), "chat_session_id": chat}, 201)
	id := ref["id"].(string)
	ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	task := f.Task(t, agent, testutil.Cols{"chat_session_id": chat, "runtime_id": runtime, "status": "completed"})
	ctx = WithSelection(ctx, id, int32(ref["active_revision"].(float64)), f.user)
	err := Capture(ctx, f.q, uid(f.ws), uid(f.user), uid(chat), pgtype.UUID{}, uid(task))
	if err != nil {
		t.Fatal(err)
	}
	message := f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "assistant", "content": "Proposed plan\n```mermaid\nflowchart LR\nn0-->n1\n```", "task_id": task})
	ref = f.request(t, "GET", "/references/"+id, nil, 200)
	if ref["proposal_ready"] != true {
		t.Fatal("missing confirmation action")
	}
	f.Exec(t, "UPDATE chat_message SET created_at=now()-interval '2 seconds' WHERE id=$1", message)
	f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "user", "content": "Adjust the plan first"})
	ref = f.request(t, "GET", "/references/"+id, nil, 200)
	if ref["proposal_ready"] == true {
		t.Fatal("old proposal action survived a newer user reply")
	}
}

func TestMissingProjectKeepsReferenceReadableWithExplicitBlocker(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	project := f.Project(t, "Will be unavailable")
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Plan", "graph": f.graph(), "project_id": project}, 201)
	id := ref["id"].(string)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: uid(id), WorkspaceID: uid(f.ws)})
	if err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "DELETE FROM project WHERE id=$1", project)
	text, err := liveContext(ctx, f.q, d)
	if err != nil || !strings.Contains(text, "unavailable") {
		t.Fatalf("missing project broke context: %s %v", text, err)
	}
}

func TestNewReferenceRequiresProjectAndPreservesWorkflowDetails(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	graph := f.graph()
	graph.Description = "目标分支 release/1.4；版本 v1.4.2；使用项目绑定的本地资源。"
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Release plan", "graph": graph, "project_id": ""}, 201)
	id := ref["id"].(string)
	if ref["project_required"] != true || ref["project_id"] != nil {
		t.Fatalf("new reference did not require a project: %+v", ref)
	}
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 422)
	selected := WithSelection(ctx, id, 1, f.user)
	if err := Capture(selected, f.q, uid(f.ws), uid(f.user), pgtype.UUID{}, pgtype.UUID{}, pgtype.UUID{}); err == nil || !strings.Contains(err.Error(), "workflow_project_required") {
		t.Fatalf("projectless reference reached capture: %v", err)
	}
	noProject := f.Fixture.Issue(t, "No-project parent")
	f.request(t, "POST", "/references", map[string]any{"name": "Bad bound plan", "graph": graph, "issue_id": noProject, "project_id": ""}, 422)
	ref = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "project_id": f.project}, 200)
	ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	if ref["active_graph"].(map[string]any)["description"] != graph.Description {
		t.Fatal("applied description was lost during layout")
	}
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: uid(id), WorkspaceID: uid(f.ws)})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := f.q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rev.Text, graph.Description) {
		t.Fatal("Mika's immutable reference omitted the description")
	}
	parent := f.Issue(t, "Project parent")
	ref = f.request(t, "POST", "/references/"+id+"/bind", map[string]any{"version": version(ref), "issue_id": parent}, 200)
	if ref["project_locked"] != true || ref["project_id"] != f.project {
		t.Fatal("binding did not keep the selected project")
	}
}

func TestLegacyProjectlessReferenceRemainsEditable(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	raw, err := json.Marshal(f.graph())
	if err != nil {
		t.Fatal(err)
	}
	id := f.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": f.ws, "kind": "reference", "owner_id": f.user, "name": "Legacy plan", "graph": string(raw)})
	ref := f.request(t, "GET", "/references/"+id, nil, 200)
	if ref["project_required"] != false || ref["project_id"] != nil {
		t.Fatalf("legacy marker changed: %+v", ref)
	}
	ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	if ref["active_revision"] == nil {
		t.Fatal("legacy reference could no longer be applied")
	}
}

func TestAdditionalDescriptionLimitProtectsMikaContext(t *testing.T) {
	g := validGraph()
	g.Description = strings.Repeat("v", 4001)
	found := false
	for _, problem := range Validate(g, false) {
		if problem.Field == "workflow_description" {
			found = true
		}
	}
	if !found {
		t.Fatal("oversized details accepted")
	}
}
