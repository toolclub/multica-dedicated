package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSeeyonWorkflowPanelMemberEditsRunningInstance(t *testing.T) {
	ctx := context.Background()
	op := setupManagedReview(t)
	member := dbfx.User(t, "Panel collaborator", uuidToString(op.DocumentID)+"@test.invalid")
	dbfx.Member(t, testWorkspaceID, member, "member")
	parent, err := testHandler.Queries.GetIssue(ctx, op.ParentIssueID)
	if err != nil {
		t.Fatal(err)
	}
	agent := uuidToString(parent.AssigneeID)
	original := dbfx.ChatSession(t, agent, testutil.Cols{"project_id": op.ProjectID})
	markAsMika(t, agent)
	dbfx.Exec(t, "UPDATE agent SET visibility='workspace', permission_mode='public_to' WHERE id=$1", agent)
	dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "workspace", "target_id": testWorkspaceID, "created_by": testUserID}, "agent_id=$1", agent)
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET chat_session_id=$2 WHERE id=$1", op.DocumentID, original)
	q := testHandler.Queries
	enabled, err := q.SeeyonWorkflowEnabled(ctx, op.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "INSERT INTO seeyon_workflow_config(workspace_id,enabled) VALUES($1,true) ON CONFLICT(workspace_id) DO UPDATE SET enabled=true", op.WorkspaceID)
	dbfx.Cleanup(t, "UPDATE seeyon_workflow_config SET enabled=$2 WHERE workspace_id=$1", op.WorkspaceID, enabled)

	router := chi.NewRouter()
	workflows.Register(router, q, testHandler.TxStarter, nil)
	router.Post("/api/chat/sessions", testHandler.CreateChatSession)
	router.Post("/api/chat/sessions/{sessionId}/messages", testHandler.SendChatMessage)
	router.Get("/api/chat/sessions/{sessionId}/messages", testHandler.ListChatMessages)
	router.Delete("/api/chat/sessions/{sessionId}", testHandler.DeleteChatSession)
	router.Patch("/api/chat/sessions/{sessionId}", testHandler.UpdateChatSession)
	request := func(user, method, path string, body any) *http.Request {
		t.Helper()
		return withWorkspaceMemberContextFor(t, newRequest(method, path, body), testWorkspaceID, user)
	}
	ref := uuidToString(op.DocumentID)
	const references = "/api/seeyon/workflows/references"
	path := references + "/" + ref
	lookup := func(user string) string {
		t.Helper()
		var out struct {
			SessionID *string `json:"session_id"`
		}
		testutil.Call(t, router.ServeHTTP, request(user, "GET", path+"/panel-chat?agent_id="+agent, nil)).Want(200).JSON(&out)
		if out.SessionID == nil {
			t.Fatal("missing panel session_id")
		}
		return *out.SessionID
	}
	open := func(user string, panel bool) string {
		t.Helper()
		data := map[string]any{"agent_id": agent, "project_id": uuidToString(op.ProjectID), "title": "Review plan"}
		if panel {
			data["workflow_panel_reference_id"] = ref
		}
		var out ChatSessionResponse
		testutil.Call(t, router.ServeHTTP, request(user, "POST", "/api/chat/sessions", data)).Want(201).JSON(&out)
		if out.ID == "" || out.AgentID != agent || out.CreatorID != user || out.ProjectID == nil || *out.ProjectID != uuidToString(op.ProjectID) {
			t.Fatalf("incorrect chat scope: %+v", out)
		}
		dbfx.Cleanup(t, "DELETE FROM chat_session WHERE id=$1", out.ID)
		dbfx.Cleanup(t, "DELETE FROM seeyon_workflow_panel_chat WHERE chat_session_id=$1", out.ID)
		dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE chat_session_id=$1", out.ID)
		dbfx.Cleanup(t, "DELETE FROM chat_message WHERE chat_session_id=$1", out.ID)
		dbfx.Cleanup(t, "DELETE FROM seeyon_workflow_task_snapshot WHERE task_id IN (SELECT id FROM agent_task_queue WHERE chat_session_id=$1)", out.ID)
		return out.ID
	}
	send := func(session, content string) db.AgentTaskQueue {
		t.Helper()
		var out SendChatMessageResponse
		req := request(member, "POST", "/api/chat/sessions/"+session+"/messages", map[string]string{"content": content})
		testutil.Call(t, router.ServeHTTP, req).Want(201).JSON(&out)
		task, err := q.GetAgentTask(ctx, parseUUID(out.TaskID))
		if err != nil || task.ChatSessionID != parseUUID(session) || task.OriginatorUserID != parseUUID(member) || task.IssueID.Valid {
			t.Fatalf("wrong dispatch for %s: %v", session, err)
		}
		return task
	}
	doc := func() db.SeeyonWorkflowDocument {
		t.Helper()
		d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: op.WorkspaceID, ID: op.DocumentID})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	before := doc()
	if lookup(member) != "" || lookup(testUserID) != "" || dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_panel_chat WHERE document_id=$1", ref) != 0 {
		t.Fatal("viewing the map reused the original private chat or created a new one")
	}
	session := open(member, true)
	if session == original || lookup(member) != session || open(member, true) != session || lookup(testUserID) != "" {
		t.Fatal("the member did not reopen their own conversation")
	}
	// An older command palette could submit an unbind even for a panel.
	var pinned ChatSessionResponse
	testutil.Call(t, router.ServeHTTP, request(member, "PATCH", "/api/chat/sessions/"+session, map[string]any{"project_id": nil})).Want(200).JSON(&pinned)
	if pinned.ProjectID == nil || *pinned.ProjectID != uuidToString(op.ProjectID) || lookup(member) != session {
		t.Fatal("project change split the existing panel conversation")
	}
	ownerSession := open(testUserID, true)
	if ownerSession == session || ownerSession == original || lookup(testUserID) != ownerSession || lookup(member) != session {
		t.Fatal("panel chats were not isolated by member")
	}
	first := send(session, "Rename the running plan to Address book review")
	testutil.Call(t, router.ServeHTTP, request(testUserID, "GET", "/api/chat/sessions/"+session+"/messages", nil)).Want(403)
	snap, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, first.ID)
	if err != nil || snap.DocumentID != op.DocumentID || snap.Revision != 1 || snap.ConversationUserID.Valid {
		t.Fatalf("first panel turn did not capture the applied plan: %+v %v", snap, err)
	}
	if d := doc(); d.ChatSessionID != parseUUID(original) || d.IssueID != op.ParentIssueID || d.Version != before.Version || d.OwnerID != before.OwnerID {
		t.Fatal("sending a panel turn changed the planning conversation, parent or document")
	}
	payload, err := workflows.TaskContextV2(ctx, q, first)
	if err != nil || payload == nil || !payload.Managed || payload.WorkflowID != ref || payload.Role != "coordinator" || !strings.Contains(payload.Summary, "in place, never its template") {
		t.Fatalf("Mika did not receive the managed coordinator context: %+v %v", payload, err)
	}

	markTaskRunning(t, ctx, uuidToString(first.ID))
	asMika := func(method, target string, body any) *testutil.Response {
		t.Helper()
		req := request(member, method, target, body)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agent)
		req.Header.Set("X-Task-ID", uuidToString(first.ID))
		return testutil.Call(t, router.ServeHTTP, req).Want(200)
	}
	type panelRef struct {
		ID        string
		Existing  bool
		PanelChat bool `json:"panel_chat"`
	}
	var refs []panelRef
	testutil.Call(t, router.ServeHTTP, request(member, "GET", references+"?chat_session_id="+session, nil)).Want(200).JSON(&refs)
	if len(refs) != 1 || refs[0].ID != ref || !refs[0].PanelChat {
		t.Fatalf("ordinary chat history lost its panel reference: %+v", refs)
	}
	refs = nil
	asMika("GET", references+"?chat_session_id="+session, nil).JSON(&refs)
	if len(refs) != 1 || refs[0].ID != ref {
		t.Fatal("Mika could not locate the parent workflow from its panel session")
	}
	var existing panelRef
	asMika("POST", references, map[string]string{"name": "Address book review"}).JSON(&existing)
	if existing.ID != ref || !existing.Existing || !existing.PanelChat {
		t.Fatalf("create did not reuse the existing instance: %+v", existing)
	}
	asMika("PATCH", path, map[string]any{"version": before.Version, "name": "Address book review"})
	asMika("POST", path+"/apply", map[string]any{"version": doc().Version})
	applied := doc()
	if applied.ID != op.DocumentID || applied.Name != "Address book review" || applied.ActiveRevision.Int32 <= 1 || applied.ChatSessionID != before.ChatSessionID || applied.IssueID != before.IssueID {
		t.Fatalf("Mika did not apply to the existing instance: %+v", applied)
	}
	// A retry of the first turn still sees its original revision, while a fresh
	// turn from chat history must see the newly applied revision.
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='failed', failure_reason='provider_network', completed_at=now() WHERE id=$1", first.ID)
	retry, err := q.CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	retryContext, err := workflows.TaskContextV2(ctx, q, retry)
	if err != nil || retryContext == nil || retryContext.WorkflowID != ref || retryContext.Revision != 1 || retryContext.Role != "coordinator" {
		t.Fatalf("retry lost the original scope: %+v %v", retryContext, err)
	}
	followup := send(lookup(member), "Which step is next?")
	latest, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, followup.ID)
	if err != nil || latest.DocumentID != op.DocumentID || latest.Revision != applied.ActiveRevision.Int32 {
		t.Fatalf("follow-up missed the new revision: %+v %v", latest, err)
	}
	frozen, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, first.ID)
	if err != nil || frozen.Revision != 1 {
		t.Fatalf("updated first turn retroactively: %+v %v", frozen, err)
	}
	ordinary := send(open(member, false), "What can you help me with?")
	if unrelated, err := workflows.TaskContextV2(ctx, q, ordinary); err != nil || unrelated != nil {
		t.Fatalf("ordinary chat inherited a panel workflow: %+v %v", unrelated, err)
	}
	testutil.Call(t, router.ServeHTTP, request(member, "DELETE", "/api/chat/sessions/"+session, nil)).Want(204)
	if lookup(member) != "" || lookup(testUserID) != ownerSession || dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_panel_chat WHERE chat_session_id=$1", session) != 0 {
		t.Fatal("deleting a member's panel affected another chat or left a stale mapping")
	}
	if d := doc(); d.ChatSessionID != before.ChatSessionID || d.IssueID != op.ParentIssueID || d.Version != applied.Version || d.DeletedAt.Valid {
		t.Fatal("deleting the panel detached or changed the running plan")
	}
	if dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_node WHERE document_id=$1 AND issue_id=$2 AND round=1 AND state='review'", op.DocumentID, op.IssueID) != 1 {
		t.Fatal("the existing review issue lost its binding or changed round")
	}
}
