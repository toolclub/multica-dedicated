package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSeeyonWorkflowParentOwnsCoordinatorWithoutStartingDuplicateRun(t *testing.T) {
	ctx := context.Background()
	agent, chat, runtime, _ := setupDirectChatSession(t, ctx, "Workflow coordination")
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "chat_session_id": chat, "originator_user_id": testUserID, "accountable_user_id": testUserID, "initiator_user_id": testUserID, "status": "running"})
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "review", Title: "Review", Description: "Review delivery", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}}}, Edges: []workflows.Edge{}}
	raw, _ := json.Marshal(graph)
	ref := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": testWorkspaceID, "kind": "reference", "orchestration_required": false, "owner_id": testUserID, "chat_session_id": chat, "name": "Coordination plan", "graph": raw, "active_revision": 1, "version": 1})
	dbfx.InsertNoID(t, "seeyon_workflow_revision", testutil.Cols{"document_id": ref, "revision": 1, "name": "Coordination plan", "graph": raw, "text": workflows.Render(ref, "Coordination plan", 1, graph), "created_by": testUserID}, "document_id=$1", ref)
	dbfx.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{"task_id": task, "workspace_id": testWorkspaceID, "document_id": ref, "revision": 1, "text": "Coordination plan"}, "task_id=$1", task)
	enabled, err := testHandler.Queries.SeeyonWorkflowEnabled(ctx, parseUUID(testWorkspaceID))
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "INSERT INTO seeyon_workflow_config (workspace_id,enabled) VALUES ($1,true) ON CONFLICT (workspace_id) DO UPDATE SET enabled=true", testWorkspaceID)
	t.Cleanup(func() {
		dbfx.Exec(t, "UPDATE seeyon_workflow_config SET enabled=$2 WHERE workspace_id=$1", testWorkspaceID, enabled)
	})
	create := func(body map[string]any, want int) IssueResponse {
		t.Helper()
		req := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, body)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agent)
		req.Header.Set("X-Task-ID", task)
		var out IssueResponse
		testutil.Call(t, testHandler.CreateIssue, req).Want(want).JSON(&out)
		return out
	}
	project := dbfx.Project(t, "Ordinary chat project")
	dbfx.Exec(t, "UPDATE chat_session SET project_id=$2 WHERE id=$1", chat, project)
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET orchestration_required=true WHERE id=$1", ref)
	create(map[string]any{"title": "No accidental standalone issue"}, 409)
	create(map[string]any{"title": "Contradictory binding", "standalone": true, "workflow_reference_id": ref, "workflow_revision": 1}, 400)
	separate := create(map[string]any{"title": "Separate approval notes", "standalone": true, "assignee_type": "member", "assignee_id": testUserID}, 201)
	t.Cleanup(func() { cleanupChildDoneIssue(separate.ID) })
	if separate.ProjectID == nil || *separate.ProjectID != project || separate.ParentIssueID != nil || separate.AssigneeID == nil || *separate.AssigneeID != testUserID {
		t.Fatalf("independent issue scope: %+v", separate)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND origin_id=$2 AND origin_type='agent_create'", separate.ID, task); n != 1 {
		t.Fatal("source task attribution lost")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_document WHERE id=$1 AND issue_id IS NULL AND chat_session_id=$2 AND version=1", ref, chat); n != 1 {
		t.Fatal("independent issue changed its chat's workflow")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", ref); n != 0 {
		t.Fatal("independent issue started execution")
	}
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET orchestration_required=false WHERE id=$1", ref)
	before := dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id=$1", testWorkspaceID)
	create(map[string]any{"title": "Wrong workflow coordinator", "assignee_type": "member", "assignee_id": testUserID}, 422)
	if got := dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id=$1", testWorkspaceID); got != before {
		t.Fatal("rejected coordinator created Issue")
	}
	parent := create(map[string]any{"title": "Workflow coordinated parent", "status": "in_progress"}, 201)
	t.Cleanup(func() { cleanupChildDoneIssue(parent.ID) })
	if parent.AssigneeType == nil || *parent.AssigneeType != "agent" || parent.AssigneeID == nil || *parent.AssigneeID != agent {
		t.Fatalf("coordinator not assigned: %+v", parent)
	}
	if n := countPendingTasksForAgent(t, parent.ID, agent); n != 0 {
		t.Fatalf("started %d duplicate parent runs", n)
	}
	doc, err := testHandler.Queries.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: parseUUID(ref), WorkspaceID: parseUUID(testWorkspaceID)})
	if err != nil || uuidToString(doc.IssueID) != parent.ID {
		t.Fatalf("reference binding = %v, %v", doc.IssueID, err)
	}
	// The exception belongs only to the first bound coordinator. Ordinary
	// explicit assignment from the same chat keeps its usual initial run.
	ordinary := create(map[string]any{"title": "Ordinary assigned issue after coordination", "assignee_type": "agent", "assignee_id": agent}, 201)
	t.Cleanup(func() { cleanupChildDoneIssue(ordinary.ID) })
	if n := countPendingTasksForAgent(t, ordinary.ID, agent); n != 1 {
		t.Fatalf("ordinary assignment started %d runs, want 1", n)
	}
	child := dbfx.Issue(t, "Delivery stage", testutil.Cols{"parent_issue_id": parent.ID, "status": "in_progress", "assignee_type": "member", "assignee_id": testUserID})
	updateChildStatus(t, child, "done")
	runs := childDoneRuns(t, parent.ID)
	if len(runs) != 1 || runs[0].AgentID != agent {
		t.Fatalf("children_done runs = %+v", runs)
	}
	current, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(task))
	if err != nil || current.IssueID.Valid || current.Status != "running" {
		t.Fatalf("existing chat task was changed: %+v %v", current, err)
	}
}
