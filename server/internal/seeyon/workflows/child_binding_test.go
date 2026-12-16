package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCreatingParentFromWorkflowChatBindsSameReference(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtimeID := f.Runtime(t, "Parent binding runtime")
	// mat_ identifies the runtime owner in X-User-ID. The accountable human
	// who owns this private chat/reference is the task originator instead.
	runtimeOwner := f.User(t, "Runtime owner", "runtime-owner-"+f.ws+"@test.invalid")
	f.Exec(t, "UPDATE agent_runtime SET owner_id=$1 WHERE id=$2", runtimeOwner, runtimeID)
	agentID := f.Agent(t, "Mika", runtimeID)
	chatID := f.ChatSession(t, agentID)
	ref := f.request(t, "POST", "/references", map[string]any{
		"name": "登录交付", "graph": f.graph(), "chat_session_id": chatID,
	}, 201)
	refID := ref["id"].(string)
	ref = f.request(t, "POST", "/references/"+refID+"/apply", map[string]any{"version": version(ref)}, 200)
	taskID := f.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "chat_session_id": chatID,
		"originator_user_id": f.user, "accountable_user_id": f.user,
		"initiator_user_id": f.user,
	})
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	selected := WithSelection(ctx, refID, int32(ref["active_revision"].(float64)), f.user)
	if err := Capture(selected, f.q.WithTx(tx), uid(f.ws), uid(f.user), uid(chatID), pgtype.UUID{}, uid(taskID)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	parentID := f.Issue(t, "登录交付父任务")
	tx, err = f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := BindCreatedParentFromTask(ctx, f.q.WithTx(tx), uid(f.ws), uid(parentID), uid(taskID), uid(runtimeOwner)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	bound, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: uid(refID), WorkspaceID: uid(f.ws)})
	if err != nil || bound.IssueID != uid(parentID) || bound.ChatSessionID != uid(chatID) {
		t.Fatalf("same reference was not shared between chat and parent: %+v %v", bound, err)
	}
}

func TestActiveChildTaskReadsAndEditsItsWorkflowReference(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parentID := f.Issue(t, "Coordinator")
	ref := f.request(t, "POST", "/references", map[string]any{
		"name": "父任务参考", "graph": f.graph(), "issue_id": parentID,
	}, 201)
	refID := ref["id"].(string)
	ref = f.request(t, "POST", "/references/"+refID+"/apply", map[string]any{"version": version(ref)}, 200)
	childID := f.Issue(t, "Work node", testutil.Cols{"parent_issue_id": parentID})
	runtimeID := f.Runtime(t, "Child runtime")
	agentID := f.Agent(t, "Worker", runtimeID)
	taskID := f.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": childID,
		"originator_user_id": f.user, "accountable_user_id": f.user, "status": "running",
	})
	task, err := f.q.GetAgentTask(ctx, uid(taskID))
	if err != nil {
		t.Fatal(err)
	}
	text, err := TaskContext(ctx, f.q, task)
	if err != nil || !strings.Contains(text, "父任务参考") || !strings.Contains(text, `role="worker"`) {
		t.Fatalf("child missing parent context: %q %v", text, err)
	}
	headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", taskID, "X-Agent-ID", agentID}
	f.request(t, "GET", "/references/"+refID, nil, 200, headers...)
	f.request(t, "PATCH", "/references/"+refID, map[string]any{"version": version(ref), "name": "Collaborating worker update"}, 200, headers...)
	current := f.request(t, "GET", "/references/"+refID, nil, 200)
	if current["name"] != "Collaborating worker update" {
		t.Fatal("child task could not update its workflow reference")
	}
}

func TestAutomaticChildLinkUsesTaskOriginatorNotRuntimeOwner(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parentID := f.Issue(t, "Parent")
	ref := f.request(t, "POST", "/references", map[string]any{
		"name": "参考", "graph": f.graph(), "issue_id": parentID,
	}, 201)
	refID := ref["id"].(string)
	f.request(t, "POST", "/references/"+refID+"/apply", map[string]any{"version": version(ref)}, 200)
	runtimeOwner := f.User(t, "Runtime owner", "runner-"+f.ws+"@test.invalid")
	runtimeID := f.Runtime(t, "Shared runtime", testutil.Cols{"owner_id": runtimeOwner})
	agentID := f.Agent(t, "Coordinator", runtimeID)
	taskID := f.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": parentID,
		"originator_user_id": f.user, "accountable_user_id": f.user,
	})
	childID := f.Issue(t, "设计", testutil.Cols{
		"parent_issue_id": parentID, "assignee_type": "member", "assignee_id": f.user,
	})
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := BindCreatedChild(ctx, f.q.WithTx(tx), uid(f.ws), uid(parentID), uid(childID), "agent", pgtype.Text{String: "member", Valid: true}, uid(f.user), "design", uid(runtimeOwner), uid(taskID)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	bound, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: uid(refID), WorkspaceID: uid(f.ws)})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := DecodeGraph(bound.Graph)
	if err != nil || graph.Nodes[0].IssueID != childID {
		t.Fatalf("task originator's node did not bind: %+v %v", graph, err)
	}
}

func TestConcurrentMixedAssigneeLinksPreserveEveryNode(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	other := f.User(t, "Reviewer", "mixed-"+f.ws+"@test.invalid")
	f.Member(t, f.ws, other, "member")
	a := f.Agent(t, "Developer", "")
	b := f.Agent(t, "Tester", "")
	sqA := f.Squad(t, "Development", a)
	sqB := f.Squad(t, "Testing", b)
	actors := []Assignee{{Type: "member", ID: f.user}, {Type: "member", ID: other}, {Type: "agent", ID: a}, {Type: "agent", ID: b}, {Type: "squad", ID: sqA}, {Type: "squad", ID: sqB}}
	g := EmptyGraph()
	parent := f.Issue(t, "Mixed coordinator")
	children := make([]string, len(actors))
	for i := range actors {
		g.Nodes = append(g.Nodes, Node{ID: fmt.Sprint(i), Title: "Stage", Description: "Deliver stage", Assignee: &actors[i]})
		children[i] = f.Issue(t, "Stage", testutil.Cols{"parent_issue_id": parent, "assignee_type": actors[i].Type, "assignee_id": actors[i].ID})
	}
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Mixed plan", "graph": g, "issue_id": parent}, 201)
	id := ref["id"].(string)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	var wg sync.WaitGroup
	failures := make(chan error, len(actors))
	for i, actor := range actors {
		wg.Add(1)
		go func(i int, actor Assignee) {
			defer wg.Done()
			tx, err := f.Pool.Begin(ctx)
			if err != nil {
				failures <- err
				return
			}
			defer tx.Rollback(ctx)
			err = BindCreatedChild(ctx, f.q.WithTx(tx), uid(f.ws), uid(parent), uid(children[i]), "member", pgtype.Text{String: actor.Type, Valid: true}, uid(actor.ID), fmt.Sprint(i), uid(f.user), pgtype.UUID{})
			if err == nil {
				err = tx.Commit(ctx)
			}
			failures <- err
		}(i, actor)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: uid(id), WorkspaceID: uid(f.ws)})
	if err != nil {
		t.Fatal(err)
	}
	linked, err := DecodeGraph(d.Graph)
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range linked.Nodes {
		if n.IssueID != children[i] {
			t.Fatalf("lost concurrent node %d: %+v", i, n)
		}
	}
	rev, err := f.q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
	if err != nil || !json.Valid(rev.Graph) || string(rev.Graph) != string(d.Graph) {
		t.Fatalf("active graph diverged: %v", err)
	}
}

func TestDeepSquadDescendantsCollaborateOnTheirNearestPlan(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	root := f.Issue(t, "Coordinator")
	child := f.Issue(t, "Squad stage", testutil.Cols{"parent_issue_id": root})
	leaf := f.Issue(t, "Delegated work", testutil.Cols{"parent_issue_id": child})
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Root reference", "graph": f.graph(), "issue_id": root}, 201)
	id := ref["id"].(string)
	ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	runtime := f.Runtime(t, "Squad runtime")
	agent := f.Agent(t, "Squad worker", runtime)
	taskID := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": leaf, "originator_user_id": f.user, "accountable_user_id": f.user, "status": "running"})
	task, err := f.q.GetAgentTask(ctx, uid(taskID))
	if err != nil {
		t.Fatal(err)
	}
	text, err := TaskContext(ctx, f.q, task)
	if err != nil || !strings.Contains(text, "Root reference") {
		t.Fatalf("lost deep descendant reference: %q %v", text, err)
	}
	headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", taskID, "X-Agent-ID", agent}
	f.request(t, "GET", "/references/"+id, nil, 200, headers...)
	f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "name": "Collaborating nested worker"}, 200, headers...)
	req := testutil.JSONRequest("GET", "/api/seeyon/workflows/references?issue_id="+child+"&inherit=true", nil)
	var docs []map[string]any
	testutil.Call(t, f.router.ServeHTTP, req).Want(200).JSON(&docs)
	if len(docs) != 1 || docs[0]["id"] != id {
		t.Fatalf("UI lost ancestor reference: %+v", docs)
	}
	// A closer coordinator takes precedence for future tasks, never a retry.
	closer := f.request(t, "POST", "/references", map[string]any{"name": "Squad reference", "graph": f.graph(), "issue_id": child}, 201)
	f.request(t, "POST", "/references/"+closer["id"].(string)+"/apply", map[string]any{"version": version(closer)}, 200)
	text, err = TaskContext(ctx, f.q, task)
	if err != nil || !strings.Contains(text, "Root reference") {
		t.Fatalf("retry changed snapshot: %q %v", text, err)
	}
	nextID := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": leaf, "originator_user_id": f.user, "accountable_user_id": f.user, "status": "completed"})
	next, err := f.q.GetAgentTask(ctx, uid(nextID))
	if err != nil {
		t.Fatal(err)
	}
	text, err = TaskContext(ctx, f.q, next)
	if err != nil || !strings.Contains(text, "Squad reference") {
		t.Fatalf("nearest coordinator ignored: %q %v", text, err)
	}
	// Corrupt historical hierarchies cannot recurse forever or cross workspaces.
	f.Exec(t, "UPDATE issue SET parent_issue_id=$1 WHERE id=$2", leaf, root)
	docsDB, err := f.q.SeeyonFindWorkflowIssueContext(ctx, db.SeeyonFindWorkflowIssueContextParams{WorkspaceID: uid(f.ws), IssueID: uid(leaf)})
	if err != nil || len(docsDB) != 1 {
		t.Fatalf("cycle-safe lookup failed: %+v %v", docsDB, err)
	}
	foreignWS := f.Workspace(t, "Foreign", "foreign-"+f.ws)
	bridge := f.Issue(t, "Invalid foreign bridge", testutil.Cols{"workspace_id": foreignWS, "parent_issue_id": root})
	isolated := f.Issue(t, "Own task under invalid foreign bridge", testutil.Cols{"parent_issue_id": bridge})
	docsDB, err = f.q.SeeyonFindWorkflowIssueContext(ctx, db.SeeyonFindWorkflowIssueContextParams{WorkspaceID: uid(f.ws), IssueID: uid(isolated)})
	if err != nil || len(docsDB) != 0 {
		t.Fatalf("ancestor lookup crossed a workspace boundary: %+v %v", docsDB, err)
	}
}

func TestChildBindingPreservesUnappliedDraft(t *testing.T) {
	for _, edit := range []string{"incomplete", "removed", "relinked"} {
		t.Run(edit, func(t *testing.T) {
			f := setupAPI(t)
			ctx := context.Background()
			f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
			parent := f.Issue(t, "Parent")
			ref := f.request(t, "POST", "/references", map[string]any{"name": "Applied", "graph": f.graph(), "issue_id": parent}, 201)
			id := ref["id"].(string)
			ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
			g := f.graph()
			repair := ""
			switch edit {
			case "incomplete":
				g.Nodes[0].Title = "Unfinished change"
				g.Nodes[0].Assignee = nil
			case "removed":
				g.Nodes = g.Nodes[1:]
				g.Edges = []Edge{}
			case "relinked":
				repair = f.Issue(t, "Repair", testutil.Cols{"parent_issue_id": parent})
				g.Nodes[0].IssueID = repair
			}
			f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "name": "Draft", "graph": g}, 200)
			child := f.Issue(t, "Dispatched", testutil.Cols{"parent_issue_id": parent})
			tx, err := f.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			err = BindCreatedChild(ctx, f.q.WithTx(tx), uid(f.ws), uid(parent), uid(child), "member", pgtype.Text{String: "member", Valid: true}, uid(f.user), "design", uid(f.user), pgtype.UUID{})
			if err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: uid(id), WorkspaceID: uid(f.ws)})
			if err != nil {
				t.Fatal(err)
			}
			draft, _ := DecodeGraph(d.Graph)
			if edit == "incomplete" {
				g.Nodes[0].IssueID = child
			}
			want, _ := json.Marshal(g)
			got, _ := json.Marshal(draft)
			if string(want) != string(got) || d.Name != "Draft" {
				t.Fatalf("draft overwritten: %s", got)
			}
			rev, err := f.q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
			if err != nil {
				t.Fatal(err)
			}
			active, _ := DecodeGraph(rev.Graph)
			if rev.Name != "Applied" || active.Nodes[0].Title != f.graph().Nodes[0].Title || active.Nodes[0].Assignee == nil || active.Nodes[0].IssueID != child {
				t.Fatalf("pending draft leaked into active plan: %+v", active)
			}
		})
	}
}
