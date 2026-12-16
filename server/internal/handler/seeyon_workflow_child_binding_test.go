package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// A child Issue and its visible graph link commit together. Invalid and
// duplicate node IDs must leave no orphan child under the parent.
func TestSeeyonWorkflowChildIssueAutoBindingIsAtomic(t *testing.T) {
	ctx := context.Background()
	parent := dbfx.Issue(t, "Workflow parent", testutil.Cols{"status": "backlog"})
	// dbfx.Issue allocates fixture numbers from MAX(issue.number) without
	// advancing workspace.issue_counter. Align the allocator for real CreateIssue.
	var originalCounter int
	if err := testPool.QueryRow(ctx, "SELECT issue_counter FROM workspace WHERE id=$1", testWorkspaceID).Scan(&originalCounter); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE workspace SET issue_counter=(SELECT COALESCE(MAX(number),0) FROM issue WHERE workspace_id=$1) WHERE id=$1", testWorkspaceID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, "UPDATE workspace SET issue_counter=$2 WHERE id=$1", testWorkspaceID, originalCounter)
	})
	graph := map[string]any{
		"nodes": []map[string]any{{
			"id": "design", "title": "产品设计", "description": "设计并提交方案",
			"assignee": map[string]any{"type": "member", "id": testUserID, "name": "Owner"},
			"position": map[string]int{"x": 0, "y": 0},
		}},
		"edges": []any{},
	}
	raw, err := json.Marshal(graph)
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "INSERT INTO seeyon_workflow_config(workspace_id,enabled) VALUES($1,true) ON CONFLICT(workspace_id) DO UPDATE SET enabled=true", testWorkspaceID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, "DELETE FROM seeyon_workflow_config WHERE workspace_id=$1", testWorkspaceID)
	})
	ref := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{
		"workspace_id": testWorkspaceID, "kind": "reference", "orchestration_required": false, "owner_id": testUserID,
		"name": "交付参考", "graph": string(raw), "version": 1,
		"active_revision": 1, "issue_id": parent,
	})
	dbfx.InsertNoID(t, "seeyon_workflow_revision", testutil.Cols{
		"document_id": ref, "revision": 1, "name": "交付参考", "graph": string(raw),
		"text": "原始参考", "created_by": testUserID,
	}, "document_id=$1", ref)
	countChildren := func() int {
		t.Helper()
		var count int
		if err := testPool.QueryRow(ctx, "SELECT count(*) FROM issue WHERE parent_issue_id=$1", parent).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	create := func(nodeID string) (int, string) {
		t.Helper()
		req := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/issues", map[string]any{
			"title": "产品设计", "description": "设计并提交方案", "status": "backlog",
			"parent_issue_id": parent, "assignee_type": "member", "assignee_id": testUserID,
			"workflow_node_id": nodeID,
		}))
		response := testutil.Call(t, testHandler.CreateIssue, req)
		return response.Code, response.Body.String()
	}
	if status, body := create("missing"); status != 422 {
		t.Fatalf("unknown node status=%d body=%s", status, body)
	}
	if countChildren() != 0 {
		t.Fatal("unknown node left a child Issue")
	}
	status, body := create("design")
	if status != 201 {
		t.Fatalf("valid node status=%d body=%s", status, body)
	}
	var created IssueResponse
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	var linked string
	var revision int
	if err := testPool.QueryRow(ctx, "SELECT graph->'nodes'->0->>'issue_id', active_revision FROM seeyon_workflow_document WHERE id=$1", ref).Scan(&linked, &revision); err != nil {
		t.Fatal(err)
	}
	if linked != created.ID || revision != 2 || countChildren() != 1 {
		t.Fatalf("atomic link mismatch: linked=%s issue=%s revision=%d children=%d", linked, created.ID, revision, countChildren())
	}
	t.Cleanup(func() { _, _ = testPool.Exec(ctx, "DELETE FROM issue WHERE id=$1", created.ID) })
	if status, body := create("design"); status != 409 {
		t.Fatalf("duplicate node status=%d body=%s", status, body)
	}
	if countChildren() != 1 {
		t.Fatal("duplicate link left an extra child Issue")
	}
	// Mika's ordinary child-create command must not silently omit the mapping.
	agentID := createHandlerTestAgent(t, "Workflow coordinator", []byte("[]"))
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": parent, "runtime_id": testRuntimeID,
		"status": "running", "originator_user_id": testUserID,
		"accountable_user_id": testUserID,
	})
	agentReq := withChatTestWorkspaceCtx(t, newRequest(http.MethodPost, "/api/issues", map[string]any{
		"title": "额外子任务", "status": "backlog", "parent_issue_id": parent,
	}))
	agentReq.Header.Set("X-Actor-Source", "task_token")
	agentReq.Header.Set("X-Agent-ID", agentID)
	agentReq.Header.Set("X-Task-ID", taskID)
	response := testutil.Call(t, testHandler.CreateIssue, agentReq).Want(422)
	if !json.Valid(response.Body.Bytes()) || countChildren() != 1 {
		t.Fatalf("unmapped agent child was persisted: %s", response.Body.String())
	}
}
