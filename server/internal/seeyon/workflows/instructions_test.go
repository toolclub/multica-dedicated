package workflows

import (
	"context"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestWorkflowInstructionRouting(t *testing.T) {
	for _, canEdit := range []bool{false, true} {
		if got := composeReferenceContext(db.SeeyonWorkflowTaskSnapshot{Text: "请设计一个工作流 workflow"}, canEdit, "facts"); got != "" {
			t.Fatal("ordinary wording injected visual workflow instructions")
		}
	}
	snapshot := db.SeeyonWorkflowTaskSnapshot{DocumentID: uid("00000000-0000-0000-0000-000000000001"), Text: "Pinned plan: release/1.4"}
	coordinator := composeReferenceContext(snapshot, true, "current facts")
	worker := composeReferenceContext(snapshot, false, "current facts")
	for _, got := range []string{coordinator, worker} {
		if !strings.HasPrefix(got, snapshot.Text) || !strings.HasSuffix(got, "current facts") || !strings.Contains(got, "Workflow project and delivery notes") {
			t.Fatal("plan, project constraints or facts were omitted")
		}
	}
	if !strings.Contains(coordinator, `role="coordinator"`) || !strings.Contains(coordinator, "Plan before first dispatch") || !strings.Contains(coordinator, "--workflow-node") {
		t.Fatal("coordinator lost planning and node binding rules")
	}
	if !strings.Contains(coordinator, "assigns the parent to the current coordinating agent automatically") || !strings.Contains(coordinator, "does not start a duplicate run") || !strings.Contains(coordinator, "default stage wakeup cannot run") {
		t.Fatal("coordinator lost ownership verification and duplicate-run prevention rules")
	}
	if !strings.Contains(worker, `role="worker"`) || !strings.Contains(worker, "inherited, read-only reference") || strings.Contains(worker, "Plan before first dispatch") || strings.Contains(worker, "--workflow-node") {
		t.Fatal("worker inherited coordinating permissions or planning duties")
	}
	if !strings.Contains(coordinator, "does NOT close the children_done stage barrier") || !strings.Contains(coordinator, "--until-issue-state in_review") || !strings.Contains(coordinator, "reuse an equivalent enabled wait") {
		t.Fatal("coordinator lost native review-handoff waits or their deduplication rule")
	}
	if strings.Contains(worker, "wakeup create") || !strings.Contains(worker, "real platform mention") || !strings.Contains(worker, "Do not approve your own deliverable") {
		t.Fatal("worker lost delivery reporting or received coordinator wakeup configuration duties")
	}
}

func TestWorkflowContextRoutingPreservesOrdinaryChatAndBusinessNotes(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtime := f.Runtime(t, "Routing runtime")
	const businessNotes = "V8 测试技能保持不变；没有附加画布时按目标编排。"
	agent := f.Agent(t, "Mika", runtime, testutil.Cols{"instructions": businessNotes})
	chat := f.ChatSession(t, agent)
	f.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "user", "content": "请设计一个工作流 workflow，直接按提示词编排。"})
	newTask := func(session, issue string) db.AgentTaskQueue {
		t.Helper()
		cols := testutil.Cols{"runtime_id": runtime, "status": "completed", "originator_user_id": f.user, "accountable_user_id": f.user, "initiator_user_id": f.user}
		if session != "" {
			cols["chat_session_id"] = session
		}
		if issue != "" {
			cols["issue_id"] = issue
		}
		id := f.Task(t, agent, cols)
		task, err := f.q.GetAgentTask(ctx, uid(id))
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	read := func(task db.AgentTaskQueue) string {
		t.Helper()
		text, err := TaskContext(ctx, f.q, task)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	ordinary := newTask(chat, "")
	if text := read(ordinary); text != "" {
		t.Fatal("workflow feature switch or message wording changed ordinary chat")
	}
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Attached plan", "graph": f.graph(), "chat_session_id": chat}, 201)
	id := ref["id"].(string)
	if text := read(newTask(chat, "")); text != "" {
		t.Fatal("an unapplied draft activated visual workflow rules")
	}
	ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	if text := read(ordinary); text != "" {
		t.Fatal("retry adopted a plan attached after the turn started")
	}
	coordinator := newTask(chat, "")
	before := read(coordinator)
	if !strings.Contains(before, `role="coordinator"`) {
		t.Fatal("applied chat reference did not select coordinator rules")
	}
	parent := f.Issue(t, "Coordinator parent")
	f.request(t, "POST", "/references/"+id+"/bind", map[string]any{"version": version(ref), "issue_id": parent}, 200)
	child := f.Issue(t, "Worker", testutil.Cols{"parent_issue_id": parent})
	worker := read(newTask("", child))
	if !strings.Contains(worker, `role="coordinator"`) {
		t.Fatal("workflow participant did not receive collaboration capabilities")
	}
	if got := read(newTask(f.ChatSession(t, agent), "")); got != "" {
		t.Fatal("reference leaked between conversations using the same Mika")
	}
	if got := read(coordinator); got != before {
		t.Fatal("retry changed its existing reference context")
	}
	stored, err := f.q.GetAgent(ctx, uid(agent))
	if err != nil || stored.Instructions != businessNotes {
		t.Fatalf("context assembly changed editable business notes: %v", err)
	}
}
