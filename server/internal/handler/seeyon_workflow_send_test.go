package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSeeyonWorkflowSendAndIssueCreationAreAtomic(t *testing.T) {
	ctx := context.Background()
	_, sessionID, _, _ := setupDirectChatSession(t, ctx, "Reference send atomicity")
	wasEnabled, err := testHandler.Queries.SeeyonWorkflowEnabled(ctx, parseUUID(testWorkspaceID))
	if err != nil {
		t.Fatal(err)
	}
	if err = testHandler.Queries.SeeyonSetWorkflowEnabled(ctx, db.SeeyonSetWorkflowEnabledParams{WorkspaceID: parseUUID(testWorkspaceID), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = testHandler.Queries.SeeyonSetWorkflowEnabled(ctx, db.SeeyonSetWorkflowEnabledParams{WorkspaceID: parseUUID(testWorkspaceID), Enabled: wasEnabled})
	})
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "review", Title: "人工确认", Description: "确认本次需求", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}}}, Edges: []workflows.Edge{}}
	raw, _ := json.Marshal(graph)
	ref := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": testWorkspaceID, "kind": "reference", "owner_id": testUserID, "name": "确认流程", "graph": raw, "active_revision": 2, "version": 3})
	dbfx.InsertNoID(t, "seeyon_workflow_revision", testutil.Cols{"document_id": ref, "revision": 2, "name": "确认流程", "graph": raw, "text": workflows.Render(ref, "确认流程", 2, graph), "created_by": testUserID}, "document_id=$1", ref)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE chat_session_id=$1", sessionID)
	dbfx.Cleanup(t, "DELETE FROM chat_message WHERE chat_session_id=$1", sessionID)
	dbfx.Cleanup(t, "DELETE FROM seeyon_workflow_task_snapshot WHERE document_id=$1", ref)
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", ref, []byte(`{"nodes":[],"edges":[]}`))
	send := func(reference string, status int) SendChatMessageResponse {
		t.Helper()
		req := withURLParam(newRequest(http.MethodPost, "/api/chat-sessions/"+sessionID+"/messages", map[string]any{"content": "按这个流程讨论", "workflow_reference_id": reference, "workflow_revision": 2}), "sessionId", sessionID)
		req = chatPendingCtxAs(t, req, testUserID)
		var out SendChatMessageResponse
		testutil.Call(t, testHandler.SendChatMessage, req).Want(status).JSON(&out)
		return out
	}
	send(ref, 422)
	send(uuid.NewString(), 404)
	if got := dbfx.Count(t, "SELECT count(*) FROM chat_message WHERE chat_session_id=$1", sessionID); got != 0 {
		t.Fatalf("failed send wrote %d messages", got)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1", sessionID); got != 0 {
		t.Fatalf("failed send enqueued %d tasks", got)
	}
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", ref, raw)
	sent := send(ref, 201)
	snap, err := testHandler.Queries.SeeyonGetWorkflowTaskSnapshot(ctx, parseUUID(sent.TaskID))
	if err != nil || uuidToString(snap.DocumentID) != ref || snap.Revision != 2 {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	before := dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id=$1", testWorkspaceID)
	req := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{"title": "Invalid reference parent", "workflow_reference_id": ref, "workflow_revision": 999})
	testutil.Call(t, testHandler.CreateIssue, req).Want(409)
	if got := dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id=$1", testWorkspaceID); got != before {
		t.Fatal("failed reference created an issue")
	}
	messages, err := testHandler.Queries.ListChatMessages(ctx, parseUUID(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	out := make([]ChatMessageResponse, len(messages))
	if err = testHandler.hydrateWorkflowMessages(ctx, messages, out); err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].WorkflowReferenceID != ref || out[0].WorkflowRevision != 2 {
		t.Fatalf("historical attachment lost: %+v", out)
	}
}
