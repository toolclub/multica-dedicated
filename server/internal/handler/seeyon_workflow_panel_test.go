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

func setupWorkflowPanel(t *testing.T) (workflows.WorkflowOperation, string, string, *chi.Mux) {
	t.Helper()
	ctx := context.Background()
	op := setupManagedReview(t)
	member := dbfx.User(t, "Panel collaborator", uuidToString(op.DocumentID)+"@test.invalid")
	dbfx.Member(t, testWorkspaceID, member, "member")
	parent, err := testHandler.Queries.GetIssue(ctx, op.ParentIssueID)
	if err != nil {
		t.Fatal(err)
	}
	agent := uuidToString(parent.AssigneeID)
	markAsMika(t, agent)
	dbfx.Exec(t, "UPDATE agent SET visibility='workspace', permission_mode='public_to' WHERE id=$1", agent)
	dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "workspace", "target_id": testWorkspaceID, "created_by": testUserID}, "agent_id=$1", agent)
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
	return op, member, agent, router
}

func TestSeeyonWorkflowPanelMemberEditsRunningInstance(t *testing.T) {
	ctx := context.Background()
	op, member, agent, router := setupWorkflowPanel(t)
	q := testHandler.Queries
	original := dbfx.ChatSession(t, agent, testutil.Cols{"project_id": op.ProjectID})
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET chat_session_id=$2 WHERE id=$1", op.DocumentID, original)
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

func TestSeeyonWorkflowPanelMemberEditsTemplate(t *testing.T) {
	op, member, agent, router := setupWorkflowPanel(t)
	const templates = "/api/seeyon/workflows/templates"
	const references = "/api/seeyon/workflows/references"
	const sessions = "/api/chat/sessions"
	request := func(user, method, path string, body any) *http.Request {
		t.Helper()
		return withWorkspaceMemberContextFor(t, newRequest(method, path, body), testWorkspaceID, user)
	}
	type doc struct {
		Graph          workflows.Graph
		ID             string
		Kind           string
		Name           string
		Version        int
		Published      bool
		ActiveRevision int    `json:"active_revision"`
		ActiveName     string `json:"active_name"`
		PanelChat      bool   `json:"panel_chat"`
		Existing       bool
	}
	var draft doc
	testutil.Call(t, router.ServeHTTP, request(testUserID, "POST", templates, map[string]string{"name": "Address book"})).Want(201).JSON(&draft)
	dbfx.Cleanup(t, "DELETE FROM seeyon_workflow_document WHERE id=$1", draft.ID)
	dbfx.Cleanup(t, "DELETE FROM seeyon_workflow_revision WHERE document_id=$1", draft.ID)
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET source_template_id=$2 WHERE id=$1", op.DocumentID, draft.ID)
	path := templates + "/" + draft.ID
	lookup := func(user string) string {
		t.Helper()
		var out struct {
			SessionID string `json:"session_id"`
		}
		testutil.Call(t, router.ServeHTTP, request(user, "GET", path+"/panel-chat?agent_id="+agent, nil)).Want(200).JSON(&out)
		return out.SessionID
	}
	open := func() string {
		t.Helper()
		var out ChatSessionResponse
		testutil.Call(t, router.ServeHTTP, request(member, "POST", sessions, map[string]string{"agent_id": agent, "workflow_panel_reference_id": draft.ID})).Want(201).JSON(&out)
		if out.ID == "" || out.ProjectID != nil || out.CreatorID != member {
			t.Fatalf("unexpected template session: %+v", out)
		}
		return out.ID
	}
	if lookup(member) != "" {
		t.Fatal("opening an empty template created a conversation")
	}
	testutil.Call(t, router.ServeHTTP, request(member, "GET", references+"/"+draft.ID+"/panel-chat?agent_id="+agent, nil)).Want(404)
	session := open()
	dbfx.Cleanup(t, "DELETE FROM chat_session WHERE id=$1", session)
	dbfx.Cleanup(t, "DELETE FROM seeyon_workflow_panel_chat WHERE chat_session_id=$1", session)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE chat_session_id=$1", session)
	dbfx.Cleanup(t, "DELETE FROM chat_message WHERE chat_session_id=$1", session)
	if lookup(member) != session || lookup(testUserID) != "" || open() != session {
		t.Fatal("template conversation scope mismatch")
	}
	var sent SendChatMessageResponse
	testutil.Call(t, router.ServeHTTP, request(member, "POST", sessions+"/"+session+"/messages", map[string]string{"content": "Add a manual review step and publish this template."})).Want(201).JSON(&sent)
	if dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_task_snapshot WHERE task_id=$1", sent.TaskID) != 0 {
		t.Fatal("template captured as an execution plan")
	}
	markTaskRunning(t, t.Context(), sent.TaskID)
	mika := func(method, target string, body any) *testutil.Response {
		t.Helper()
		req := request(member, method, target, body)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Task-ID", sent.TaskID)
		req.Header.Set("X-Agent-ID", agent)
		return testutil.Call(t, router.ServeHTTP, req)
	}
	var history []doc
	list := references + "?chat_session_id=" + session
	testutil.Call(t, router.ServeHTTP, request(member, "GET", list, nil)).Want(200).JSON(&history)
	if len(history) != 1 || history[0].ID != draft.ID || history[0].Kind != "template" || !history[0].PanelChat {
		t.Fatalf("wrong template chat link: %+v", history)
	}
	mika("GET", list, nil).Want(200).JSON(&history)
	if len(history) != 0 {
		t.Fatal("Mika saw an executable reference in a template chat")
	}
	for _, route := range []string{templates, references} {
		var receipt doc
		mika("POST", route, map[string]string{"name": "A duplicate"}).Want(200).JSON(&receipt)
		if receipt.ID != draft.ID || !receipt.Existing || receipt.Kind != "template" {
			t.Fatalf("create forked template panel: %+v", receipt)
		}
	}
	// Even the member's own other template is not the editor's target.
	var other doc
	testutil.Call(t, router.ServeHTTP, request(member, "POST", templates, map[string]string{"name": "Other draft"})).Want(201).JSON(&other)
	dbfx.Cleanup(t, "DELETE FROM seeyon_workflow_document WHERE id=$1", other.ID)
	mika("PATCH", templates+"/"+other.ID, map[string]any{"version": other.Version, "name": "Wrong target"}).Want(404)
	mika("GET", references+"/"+uuidToString(op.DocumentID), nil).Want(404)
	mika("GET", path, nil).Want(200)
	// A first-turn template edit can omit every position. The draft must
	// already be readable before the user decides whether to publish it.
	graph := map[string]any{
		"nodes": []map[string]string{
			{"id": "design", "title": "Design", "description": "Specify department scope"},
			{"id": "review", "title": "Review", "description": "Check department scope", "issue_id": uuidToString(op.IssueID)},
		},
		"edges": []workflows.Edge{{ID: "dependency", Source: "design", Target: "review", Kind: "dependency"}},
	}
	var saved, published, edited doc
	mika("PATCH", path, map[string]any{"version": draft.Version, "graph": graph}).Want(200).JSON(&saved)
	var reopened doc
	testutil.Call(t, router.ServeHTTP, request(member, "GET", path, nil)).Want(200).JSON(&reopened)
	if nodes := reopened.Graph.Nodes; len(nodes) != 2 || nodes[0].Position.X >= nodes[1].Position.X || reopened.Published || nodes[1].IssueID != "" {
		t.Fatalf("Mika's draft lost its dependency layout: %+v", reopened)
	}
	var manual doc
	testutil.Call(t, router.ServeHTTP, request(member, "PATCH", path, map[string]any{"version": saved.Version, "graph": graph})).Want(200).JSON(&manual)
	if nodes := manual.Graph.Nodes; len(nodes) != 2 || nodes[0].Position != nodes[1].Position || nodes[1].IssueID != uuidToString(op.IssueID) {
		t.Fatal("manual draft unexpectedly rearranged or unlinked")
	}
	// Imported issue IDs cannot replace the user's existing node binding.
	reopened.Graph.Nodes[0].Position.X = -420
	reopened.Graph.Nodes[1].IssueID = uuidToString(op.ParentIssueID)
	mika("PATCH", path, map[string]any{"version": manual.Version, "graph": reopened.Graph}).Want(200).JSON(&saved)
	if nodes := saved.Graph.Nodes; len(nodes) != 2 || nodes[0].Position.X != -420 || nodes[1].IssueID != uuidToString(op.IssueID) {
		t.Fatal("Mika replaced a non-overlapping layout or a member's issue link")
	}
	mika("POST", path+"/publish", map[string]any{"version": saved.Version}).Want(200).JSON(&published)
	if !published.Published || published.ActiveRevision == 0 || published.ID != draft.ID {
		t.Fatalf("not published: %+v", published)
	}
	mika("PATCH", path, map[string]any{"version": published.Version, "name": "Review draft"}).Want(200).JSON(&edited)
	if edited.Name != "Review draft" || edited.ActiveName != draft.Name || edited.ActiveRevision != published.ActiveRevision || lookup(member) != session {
		t.Fatalf("draft changed release or lost conversation: %+v", edited)
	}
	if dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_document WHERE id=$1 AND owner_id=$2 AND issue_id IS NULL AND chat_session_id IS NULL", draft.ID, testUserID) != 1 ||
		dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", draft.ID) != 0 ||
		dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_node WHERE document_id=$1 AND issue_id=$2 AND round=1 AND state='review'", op.DocumentID, op.IssueID) != 1 {
		t.Fatal("template edit changed ownership, bindings, or the running instance")
	}
	testutil.Call(t, router.ServeHTTP, request(member, "DELETE", sessions+"/"+session, nil)).Want(204)
	if lookup(member) != "" || dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_document WHERE id=$1 AND version=$2 AND published", draft.ID, edited.Version) != 1 {
		t.Fatal("deleting a panel changed the template or left its session behind")
	}
}

func TestSeeyonWorkflowTemplateFirstSendRetry(t *testing.T) {
	_, member, _, router := setupWorkflowPanel(t)
	const path = "/api/seeyon/workflows/templates"
	const key = "9d036ac7-3832-44db-b9b3-b7cb464b9023"
	create := func(user string) string {
		t.Helper()
		r := withWorkspaceMemberContextFor(t, newRequest("POST", path, map[string]string{"name": "Directory review", "panel_draft_key": key}), testWorkspaceID, user)
		var got struct{ ID string }
		testutil.Call(t, router.ServeHTTP, r).Want(201).JSON(&got)
		dbfx.Cleanup(t, "DELETE FROM seeyon_workflow_document WHERE id=$1", got.ID)
		return got.ID
	}
	first := create(member)
	if first == "" || create(member) != first || create(testUserID) == first {
		t.Fatal("first send retry must recover only the same member's draft")
	}
}
