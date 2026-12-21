// 发起人确认（spec CB-4/CB-5）的端到端回归：四个交互入口缺确认头必须 409 且零落库，
// 带头成功；本区智能体、无变量引用、自动化路径不受影响。 by AI.Coding
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// withWorkspaceMemberContext injects the (workspace, member) pair the real chi
// middleware would set, for a workspace other than the suite default.
func withWorkspaceMemberContext(t *testing.T, req *http.Request, workspaceID string) *http.Request {
	t.Helper()
	memberRow, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      util.MustParseUUID(testUserID),
		WorkspaceID: util.MustParseUUID(workspaceID),
	})
	if err != nil {
		t.Fatalf("load test member row for %s: %v", workspaceID, err)
	}
	req.Header.Set("X-Workspace-ID", workspaceID)
	return req.WithContext(middleware.SetMemberContext(req.Context(), workspaceID, memberRow))
}

// seedConfirmationAgent creates a publisher workspace with one agent, its own
// publisher runtime, and a share into a fresh receiving workspace. instructions
// is the credential reference surface under test.
func seedConfirmationAgent(t *testing.T, slug, instructions string) (recvWS, agentID string) {
	t.Helper()
	ctx := context.Background()
	srcWS, srcOwner := seedWorkspace(t, slug+"-src")
	recvWS, _ = seedWorkspace(t, slug+"-recv")
	// The publisher's runtime must belong to the agent's owner and its
	// workspace, so readiness reports the run as available (a private runtime
	// owned by someone else is a blocked verdict).
	runtimeID := dbfx.Runtime(t, slug+"-runtime", testutil.Cols{
		"workspace_id": srcWS,
		"owner_id":     srcOwner,
	})
	agentID = dbfx.Agent(t, slug+"-agent", runtimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"owner_id":        srcOwner,
		"visibility":      "workspace",
		"permission_mode": "public_to",
		"instructions":    instructions,
		"custom_env":      testutil.Raw("'{}'::jsonb"),
		"custom_args":     testutil.Raw("'[]'::jsonb"),
		"mcp_config":      []byte("[]"),
	})
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, agentID, recvWS, testUserID); err != nil {
		t.Fatalf("seed share: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2`, agentID, recvWS)
	})
	return recvWS, agentID
}

// createHandlerTestChatSessionInWorkspace is createHandlerTestChatSession for a
// workspace other than the suite default.
func createHandlerTestChatSessionInWorkspace(t *testing.T, workspaceID, agentID string) string {
	t.Helper()
	var sessionID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, status, explicitly_created_at)
		VALUES ($1, $2, $3, 'Credential Confirmation Chat', 'active', now())
		RETURNING id
	`, workspaceID, agentID, testUserID).Scan(&sessionID); err != nil {
		t.Fatalf("create chat session in %s: %v", workspaceID, err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM chat_session WHERE id = $1`, sessionID)
	})
	return sessionID
}

// requireCredentialSharingConfirmation turns the workspace policy on for a test.
// The default is OFF (compatibility-first), so only tests that assert the 409
// need to call this.
func requireCredentialSharingConfirmation(t *testing.T, workspaceID string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		UPDATE workspace
		SET settings = COALESCE(settings, '{}'::jsonb) || jsonb_build_object('credential_sharing_confirmation', 'required')
		WHERE id = $1
	`, workspaceID); err != nil {
		t.Fatalf("enable credential sharing confirmation: %v", err)
	}
}

// setConfirmationVariable stores one personal variable for the test user.
func setConfirmationVariable(t *testing.T, name, value string) {
	t.Helper()
	if _, err := testHandler.Variables.SetVariable(context.Background(),
		util.MustParseUUID(testUserID), name, value, nil, util.MustParseUUID(testUserID)); err != nil {
		t.Fatalf("set variable %s: %v", name, err)
	}
}

// chatTaskForSession returns the newest task of a chat session and its sealed
// credential overlay.
func chatTaskForSession(t *testing.T, sessionID string) (taskID string, overlay []byte) {
	t.Helper()
	err := testPool.QueryRow(context.Background(), `
		SELECT id, COALESCE(runtime_credential_overlay, '{}'::jsonb)
		FROM agent_task_queue
		WHERE chat_session_id = $1
		ORDER BY created_at DESC
		LIMIT 1
	`, sessionID).Scan(&taskID, &overlay)
	if err != nil {
		t.Fatalf("load chat task for session %s: %v", sessionID, err)
	}
	return taskID, overlay
}

func countChatTasks(t *testing.T, sessionID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM agent_task_queue WHERE chat_session_id = $1`, sessionID).Scan(&n); err != nil {
		t.Fatalf("count chat tasks: %v", err)
	}
	return n
}

func countIssueTasks(t *testing.T, issueID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&n); err != nil {
		t.Fatalf("count issue tasks: %v", err)
	}
	return n
}

func TestChatSharedAgentCredentialSharingConfirmation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-chat", "deploy with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")

	sessionID := createHandlerTestChatSessionInWorkspace(t, recvWS, agentID)

	send := func(confirm bool) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest("POST", "/api/chat/sessions/"+sessionID+"/messages", map[string]any{"content": "hello"})
		req = withURLParam(req, "sessionId", sessionID)
		req = withWorkspaceMemberContext(t, req, recvWS)
		if confirm {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		w := httptest.NewRecorder()
		testHandler.SendChatMessage(w, req)
		return w
	}

	// 1) Unconfirmed: 409 with the names, and NOTHING is persisted.
	w := send(false)
	if w.Code != http.StatusConflict {
		t.Fatalf("unconfirmed send: got %d %s, want 409", w.Code, w.Body.String())
	}
	var refusal struct {
		Code  string   `json:"code"`
		Names []string `json:"names"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &refusal); err != nil {
		t.Fatalf("decode refusal: %v", err)
	}
	if refusal.Code != "credential_sharing_confirmation_required" {
		t.Fatalf("code = %q", refusal.Code)
	}
	if len(refusal.Names) != 1 || refusal.Names[0] != "SHARE_TOKEN" {
		t.Fatalf("names = %v, want [SHARE_TOKEN]", refusal.Names)
	}
	if n := countChatTasks(t, sessionID); n != 0 {
		t.Fatalf("unconfirmed send enqueued %d tasks", n)
	}

	// 2) Confirmed: 201, one task, sealed overlay carries the initiator's value.
	if w := send(true); w.Code != http.StatusCreated {
		t.Fatalf("confirmed send: got %d %s, want 201", w.Code, w.Body.String())
	}
	taskID, sealed := chatTaskForSession(t, sessionID)
	if len(sealed) == 0 || string(sealed) == "{}" {
		t.Fatalf("chat task %s has no credential overlay: %s", taskID, sealed)
	}
	creds, err := testHandler.Variables.OpenOverlay(sealed)
	if err != nil {
		t.Fatalf("open overlay: %v", err)
	}
	if creds["SHARE_TOKEN"] != "share-secret" {
		t.Fatalf("overlay credentials = %v, want SHARE_TOKEN", creds)
	}
}

func TestChatSharedAgentMissingVariableRefused(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-chat-missing", "deploy with $NOT_CONFIGURED")
	requireCredentialSharingConfirmation(t, recvWS)
	sessionID := createHandlerTestChatSessionInWorkspace(t, recvWS, agentID)

	req := newRequest("POST", "/api/chat/sessions/"+sessionID+"/messages", map[string]any{"content": "hello"})
	req = withURLParam(req, "sessionId", sessionID)
	req = withWorkspaceMemberContext(t, req, recvWS)
	req.Header.Set(sharing.ConfirmationHeader, "1")
	w := httptest.NewRecorder()
	testHandler.SendChatMessage(w, req)

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing variable send: got %d %s, want 422", w.Code, w.Body.String())
	}
	var refusal struct {
		Code       string   `json:"code"`
		ReasonCode string   `json:"reason_code"`
		Detail     []string `json:"detail"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &refusal); err != nil {
		t.Fatalf("decode refusal: %v", err)
	}
	if refusal.Code != "agent_unavailable" || refusal.ReasonCode != "missing_variables" {
		t.Fatalf("refusal = %+v", refusal)
	}
	if len(refusal.Detail) != 1 || refusal.Detail[0] != "NOT_CONFIGURED" {
		t.Fatalf("detail = %v, want [NOT_CONFIGURED]", refusal.Detail)
	}
	if n := countChatTasks(t, sessionID); n != 0 {
		t.Fatalf("missing-variable send enqueued %d tasks", n)
	}
}

func TestCommentSharedAgentCredentialSharingConfirmation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-comment", "review with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	issueID := dbfx.Issue(t, "credential confirmation comment", testutil.Cols{"workspace_id": recvWS})
	key := newCommentIdempotencyKey(t)

	post := func(confirm bool) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
			"content": "[@Agent](mention://agent/" + agentID + ") please review",
		})
		req = withURLParam(req, "id", issueID)
		req = withWorkspaceMemberContext(t, req, recvWS)
		req.Header.Set(commentIdempotencyKeyHeader, key)
		if confirm {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		w := httptest.NewRecorder()
		testHandler.CreateComment(w, req)
		return w
	}

	if w := post(false); w.Code != http.StatusConflict {
		t.Fatalf("unconfirmed comment: got %d %s, want 409", w.Code, w.Body.String())
	}
	var comments, tasks int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM comment WHERE issue_id = $1`, issueID).Scan(&comments); err != nil {
		t.Fatalf("count comments: %v", err)
	}
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&tasks); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if comments != 0 || tasks != 0 {
		t.Fatalf("unconfirmed comment persisted %d comments / %d tasks, want zero", comments, tasks)
	}

	if w := post(true); w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("confirmed comment: got %d %s, want 201", w.Code, w.Body.String())
	}
	if comments := countComments(t, issueID); comments != 1 {
		t.Fatalf("confirmed comment count = %d, want exactly 1", comments)
	}
	if n := countIssueTasks(t, issueID); n != 1 {
		t.Fatalf("confirmed mention tasks = %d, want exactly 1", n)
	}
}

func countComments(t *testing.T, issueID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM comment WHERE issue_id = $1`, issueID).Scan(&n); err != nil {
		t.Fatalf("count comments: %v", err)
	}
	return n
}

func TestIssueAssignSharedAgentCredentialSharingConfirmation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-assign", "work with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	issueID := dbfx.Issue(t, "credential confirmation assign", testutil.Cols{"workspace_id": recvWS})

	assign := func(confirm bool) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest("PATCH", "/api/issues/"+issueID, map[string]any{
			"assignee_type": "agent",
			"assignee_id":   agentID,
		})
		req = withURLParam(req, "id", issueID)
		req = withWorkspaceMemberContext(t, req, recvWS)
		if confirm {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		w := httptest.NewRecorder()
		testHandler.UpdateIssue(w, req)
		return w
	}

	if w := assign(false); w.Code != http.StatusConflict {
		t.Fatalf("unconfirmed assign: got %d %s, want 409", w.Code, w.Body.String())
	}
	issue, err := testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("reload issue: %v", err)
	}
	if issue.AssigneeID.Valid {
		t.Fatalf("unconfirmed assign wrote assignee %s", util.UUIDToString(issue.AssigneeID))
	}
	if n := countIssueTasks(t, issueID); n != 0 {
		t.Fatalf("unconfirmed assign enqueued %d tasks", n)
	}

	if w := assign(true); w.Code != http.StatusOK {
		t.Fatalf("confirmed assign: got %d %s, want 200", w.Code, w.Body.String())
	}
	issue, err = testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("reload issue: %v", err)
	}
	if util.UUIDToString(issue.AssigneeID) != agentID {
		t.Fatalf("confirmed assign assignee = %s, want %s", util.UUIDToString(issue.AssigneeID), agentID)
	}
	taskID, sealed := issueTaskWithOverlay(t, issueID)
	if len(sealed) == 0 {
		t.Fatalf("assigned task %s has no credential overlay", taskID)
	}
}

func issueTaskWithOverlay(t *testing.T, issueID string) (string, []byte) {
	t.Helper()
	var taskID string
	var overlay []byte
	if err := testPool.QueryRow(context.Background(), `
		SELECT id, COALESCE(runtime_credential_overlay, '{}'::jsonb)
		FROM agent_task_queue
		WHERE issue_id = $1
		ORDER BY created_at DESC
		LIMIT 1
	`, issueID).Scan(&taskID, &overlay); err != nil {
		t.Fatalf("load issue task: %v", err)
	}
	return taskID, overlay
}

// A batch assign is one confirmation decision for the whole request: a 409 must
// leave every issue untouched (no partial write), and the confirmed retry is the
// only thing that writes.
func TestBatchAssignSharedAgentCredentialSharingConfirmation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-batch", "work with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	first := dbfx.Issue(t, "batch credential confirmation 1", testutil.Cols{"workspace_id": recvWS})
	second := dbfx.Issue(t, "batch credential confirmation 2", testutil.Cols{"workspace_id": recvWS})

	batch := func(confirm bool) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest("PATCH", "/api/issues/batch?workspace_id="+recvWS, map[string]any{
			"issue_ids": []string{first, second},
			"updates":   map[string]any{"assignee_type": "agent", "assignee_id": agentID},
		})
		req = withWorkspaceMemberContext(t, req, recvWS)
		if confirm {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		w := httptest.NewRecorder()
		testHandler.BatchUpdateIssues(w, req)
		return w
	}

	if w := batch(false); w.Code != http.StatusConflict {
		t.Fatalf("unconfirmed batch assign: got %d %s, want 409", w.Code, w.Body.String())
	}
	for _, issueID := range []string{first, second} {
		issue, err := testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
		if err != nil {
			t.Fatalf("reload issue: %v", err)
		}
		if issue.AssigneeID.Valid {
			t.Fatalf("unconfirmed batch wrote assignee on %s", issueID)
		}
		if n := countIssueTasks(t, issueID); n != 0 {
			t.Fatalf("unconfirmed batch enqueued %d tasks on %s", n, issueID)
		}
	}

	if w := batch(true); w.Code != http.StatusOK {
		t.Fatalf("confirmed batch assign: got %d %s, want 200", w.Code, w.Body.String())
	}
}

// Local agents and variable-free shared agents are unaffected: no header, no 409.
func TestCredentialSharingConfirmationNotRequired(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)

	// 1) Local agent that references a configured variable.
	localAgent := createHandlerTestAgent(t, "credential confirm local agent", []byte("[]"))
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET instructions = 'use $LOCAL_TOKEN' WHERE id = $1`, localAgent); err != nil {
		t.Fatalf("set local instructions: %v", err)
	}
	setConfirmationVariable(t, "LOCAL_TOKEN", "local-secret")
	localSession := createHandlerTestChatSession(t, localAgent)
	req := newRequest("POST", "/api/chat/sessions/"+localSession+"/messages", map[string]any{"content": "hello"})
	req = withURLParam(req, "sessionId", localSession)
	req = withChatTestWorkspaceCtx(t, req)
	w := httptest.NewRecorder()
	testHandler.SendChatMessage(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("local agent with variables: got %d %s, want 201", w.Code, w.Body.String())
	}

	// 2) Shared agent that references nothing.
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-no-refs", "just answer politely")
	requireCredentialSharingConfirmation(t, recvWS)
	sessionID := createHandlerTestChatSessionInWorkspace(t, recvWS, agentID)
	req = newRequest("POST", "/api/chat/sessions/"+sessionID+"/messages", map[string]any{"content": "hello"})
	req = withURLParam(req, "sessionId", sessionID)
	req = withWorkspaceMemberContext(t, req, recvWS)
	w = httptest.NewRecorder()
	testHandler.SendChatMessage(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("shared agent without references: got %d %s, want 201", w.Code, w.Body.String())
	}
}

// The confirmation gate lives in the interactive HTTP handlers, not in the task
// service: the channel/automation enqueue path still assembles the overlay and
// never asks for an acknowledgement (nobody could give one).
func TestChannelChatTaskCarriesCredentialsWithoutConfirmation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-channel", "deploy with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	sessionID := createHandlerTestChatSessionInWorkspace(t, recvWS, agentID)

	session, err := testHandler.Queries.GetChatSession(context.Background(), util.MustParseUUID(sessionID))
	if err != nil {
		t.Fatalf("load chat session: %v", err)
	}
	// The integration boundary marks its context exempt (the channel router and
	// Slack do this at their entry points); the workspace policy remains the
	// control for those runs.
	task, err := testHandler.TaskService.EnqueueChatTask(
		service.WithoutCredentialSharingConfirmation(context.Background()),
		session, util.MustParseUUID(testUserID), false)
	if err != nil {
		t.Fatalf("automation chat enqueue: %v", err)
	}
	if len(task.RuntimeCredentialOverlay) == 0 || string(task.RuntimeCredentialOverlay) == "{}" {
		t.Fatalf("automation chat task has no credential overlay")
	}
	creds, err := testHandler.Variables.OpenOverlay(task.RuntimeCredentialOverlay)
	if err != nil {
		t.Fatalf("open overlay: %v", err)
	}
	if creds["SHARE_TOKEN"] != "share-secret" {
		t.Fatalf("overlay credentials = %v", creds)
	}
}

// An automatic retry (the failure path, same originator) carries the parent's
// sealed credential overlay. The parent row is read before the failure commits,
// because the terminal-state trigger clears it (spec CB-2).
func TestAutoRetryInheritsCredentialOverlay(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-retry-inherit", "deploy with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	issueID := dbfx.Issue(t, "retry inherits overlay", testutil.Cols{
		"workspace_id": recvWS, "assignee_type": "agent", "assignee_id": agentID,
	})

	issue, err := testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}
	if _, err := testHandler.TaskService.EnqueueTaskForIssueByActor(
		service.WithCredentialSharingConfirmed(context.Background()), issue, util.MustParseUUID(testUserID)); err != nil {
		t.Fatalf("enqueue task: %v", err)
	}
	parentID, parentOverlay := issueTaskWithOverlay(t, issueID)
	if len(parentOverlay) == 0 || string(parentOverlay) == "{}" {
		t.Fatalf("parent task has no credential overlay")
	}
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent_task_queue SET status = 'dispatched' WHERE id = $1`, parentID); err != nil {
		t.Fatalf("dispatch parent: %v", err)
	}
	if _, _, err := testHandler.TaskService.FailTaskWithTransition(context.Background(),
		util.MustParseUUID(parentID), protocol.TaskFailRequest{Error: "timed out", FailureReason: "timeout"}); err != nil {
		t.Fatalf("fail task: %v", err)
	}

	var childID string
	var childOverlay []byte
	if err := testPool.QueryRow(context.Background(), `
		SELECT id, COALESCE(runtime_credential_overlay, '{}'::jsonb)
		FROM agent_task_queue
		WHERE parent_task_id = $1
	`, parentID).Scan(&childID, &childOverlay); err != nil {
		t.Fatalf("load retry child: %v", err)
	}
	creds, err := testHandler.Variables.OpenOverlay(childOverlay)
	if err != nil {
		t.Fatalf("open child overlay: %v", err)
	}
	if creds["SHARE_TOKEN"] != "share-secret" {
		t.Fatalf("retry child credentials = %v, want the inherited value", creds)
	}
}

// The sweeper path recovers an already-terminal task. The parent's overlay was
// cleared by the terminal-state trigger, so the retry re-resolves the SAME
// originator (spec CB-2).
func TestSweeperRetryReconstitutesCredentialOverlay(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-retry-sweeper", "deploy with $SHARE_TOKEN")
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	issueID := dbfx.Issue(t, "sweeper retry overlay", testutil.Cols{
		"workspace_id": recvWS, "assignee_type": "agent", "assignee_id": agentID,
	})
	issue, err := testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}
	if _, err := testHandler.TaskService.EnqueueTaskForIssueByActor(
		service.WithCredentialSharingConfirmed(context.Background()), issue, util.MustParseUUID(testUserID)); err != nil {
		t.Fatalf("enqueue task: %v", err)
	}
	parentID, _ := issueTaskWithOverlay(t, issueID)
	// Simulate the sweeper's input: terminal, budget left, overlay already
	// cleared (exactly what a recovered orphan looks like).
	if _, err := testPool.Exec(context.Background(), `
		UPDATE agent_task_queue
		SET status = 'failed', failure_reason = 'timeout', completed_at = now(),
		    runtime_credential_overlay = NULL
		WHERE id = $1
	`, parentID); err != nil {
		t.Fatalf("mark parent failed: %v", err)
	}
	parent, err := testHandler.Queries.GetAgentTask(context.Background(), util.MustParseUUID(parentID))
	if err != nil {
		t.Fatalf("reload parent: %v", err)
	}
	child, err := testHandler.TaskService.MaybeRetryFailedTask(context.Background(), parent)
	if err != nil {
		t.Fatalf("sweeper retry: %v", err)
	}
	if child == nil {
		t.Fatal("sweeper did not create a retry")
	}
	creds, err := testHandler.Variables.OpenOverlay(child.RuntimeCredentialOverlay)
	if err != nil {
		t.Fatalf("open retry overlay: %v", err)
	}
	if creds["SHARE_TOKEN"] != "share-secret" {
		t.Fatalf("sweeper retry credentials = %v", creds)
	}
	// The re-assembled overlay is this run's actual credential set, so the
	// sweeper child records it too (spec AU-1).
	rows := variableAuditRows(t, util.UUIDToString(child.ID))
	if len(rows) != 1 || rows[0].Name != "SHARE_TOKEN" || rows[0].UserID != testUserID {
		t.Fatalf("sweeper retry audit rows = %+v, want one SHARE_TOKEN row for %s", rows, testUserID)
	}
}

// A deferred channel issue task is assembled from the initiator at creation
// time, before the media gate lets it run (spec CB-2).
func TestDeferredChannelIssueTaskCarriesCredentialOverlay(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-deferred", "deploy with $SHARE_TOKEN")
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	issueID := dbfx.Issue(t, "deferred overlay", testutil.Cols{
		"workspace_id":  recvWS,
		"assignee_type": "agent",
		"assignee_id":   agentID,
	})
	issue, err := testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}
	task, err := testHandler.TaskService.EnqueueDeferredChannelIssueTask(context.Background(), issue, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("enqueue deferred task: %v", err)
	}
	if task.Status != "deferred" {
		t.Fatalf("task status = %q, want deferred", task.Status)
	}
	if len(task.RuntimeCredentialOverlay) == 0 || string(task.RuntimeCredentialOverlay) == "{}" {
		t.Fatalf("deferred task has no credential overlay")
	}
	creds, err := testHandler.Variables.OpenOverlay(task.RuntimeCredentialOverlay)
	if err != nil {
		t.Fatalf("open overlay: %v", err)
	}
	if creds["SHARE_TOKEN"] != "share-secret" {
		t.Fatalf("deferred credentials = %v", creds)
	}
}

// Editing a comment can ADD a mention, which starts a shared agent's run from
// the editor's credentials. The refusal must happen before the edit is written:
// a 409 that left the new text in place would be a confirmation bypass on retry.
func TestCommentEditSharedAgentCredentialSharingConfirmation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-edit", "review with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	issueID := dbfx.Issue(t, "credential confirmation edit", testutil.Cols{"workspace_id": recvWS})
	commentID := dbfx.Comment(t, issueID, "original text", testutil.Cols{
		"workspace_id": recvWS,
		"author_type":  "member",
		"author_id":    testUserID,
	})

	edit := func(confirm bool) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest("PATCH", "/api/comments/"+commentID, map[string]any{
			"content": "[@Agent](mention://agent/" + agentID + ") please review",
		})
		req = withURLParam(req, "commentId", commentID)
		req = withWorkspaceMemberContext(t, req, recvWS)
		if confirm {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		w := httptest.NewRecorder()
		testHandler.UpdateComment(w, req)
		return w
	}

	if w := edit(false); w.Code != http.StatusConflict {
		t.Fatalf("unconfirmed edit: got %d %s, want 409", w.Code, w.Body.String())
	}
	comment, err := testHandler.Queries.GetComment(context.Background(), util.MustParseUUID(commentID))
	if err != nil {
		t.Fatalf("reload comment: %v", err)
	}
	if comment.Content != "original text" {
		t.Fatalf("unconfirmed edit was persisted: %q", comment.Content)
	}
	if n := countIssueTasks(t, issueID); n != 0 {
		t.Fatalf("unconfirmed edit enqueued %d tasks", n)
	}

	if w := edit(true); w.Code != http.StatusOK {
		t.Fatalf("confirmed edit: got %d %s, want 200", w.Code, w.Body.String())
	}
	comment, err = testHandler.Queries.GetComment(context.Background(), util.MustParseUUID(commentID))
	if err != nil {
		t.Fatalf("reload comment: %v", err)
	}
	if !strings.Contains(comment.Content, "mention://agent/"+agentID) {
		t.Fatalf("confirmed edit content = %q", comment.Content)
	}
	if n := countIssueTasks(t, issueID); n != 1 {
		t.Fatalf("confirmed edit tasks = %d, want 1", n)
	}
}

// Running a quick action posts a comment whose embedded mention starts the
// configured target's run. The refusal must happen before that comment exists.
func TestQuickActionSharedAgentCredentialSharingConfirmation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-quick-action", "review with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	issueID := dbfx.Issue(t, "credential confirmation quick action", testutil.Cols{"workspace_id": recvWS})

	// The action's own target must live in its workspace, so the shared agent is
	// named in the PROMPT — the exact shape the review found ungated.
	localTarget := dbfx.Agent(t, "cred-confirm-quick-action-target", handlerTestRuntimeID(t), testutil.Cols{
		"workspace_id":    recvWS,
		"owner_id":        testUserID,
		"permission_mode": "public_to",
	})
	dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{
		"agent_id": localTarget, "target_type": "workspace", "target_id": recvWS,
	}, "agent_id = $1 AND target_type = 'workspace' AND target_id = $2", localTarget, recvWS)

	var actionID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO quick_action (
			workspace_id, name, description, assignee_type, assignee_id, prompt,
			visibility, created_by_type, created_by_id
		) VALUES ($1, 'Credential Confirmation Action', '', 'agent', $2, $3, 'public', 'member', $4)
		RETURNING id
	`, recvWS, localTarget, "[@Shared](mention://agent/"+agentID+") take a look", testUserID).Scan(&actionID); err != nil {
		t.Fatalf("seed quick action: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM quick_action WHERE id = $1`, actionID)
	})

	run := func(confirm bool) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest("POST", "/api/issues/"+issueID+"/quick-actions/"+actionID+"/run", nil)
		req = withURLParam2(req, "id", issueID, "quickActionId", actionID)
		req = withWorkspaceMemberContext(t, req, recvWS)
		if confirm {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		w := httptest.NewRecorder()
		testHandler.RunQuickAction(w, req)
		return w
	}

	if w := run(false); w.Code != http.StatusConflict {
		t.Fatalf("unconfirmed quick action: got %d %s, want 409", w.Code, w.Body.String())
	}
	if n := countComments(t, issueID); n != 0 {
		t.Fatalf("unconfirmed quick action persisted %d comments", n)
	}
	if n := countIssueTasks(t, issueID); n != 0 {
		t.Fatalf("unconfirmed quick action enqueued %d tasks", n)
	}

	if w := run(true); w.Code != http.StatusCreated {
		t.Fatalf("confirmed quick action: got %d %s, want 201", w.Code, w.Body.String())
	}
	if n := countComments(t, issueID); n != 1 {
		t.Fatalf("confirmed quick action comments = %d, want 1", n)
	}
	// One run for the action's local target and one for the shared mention.
	if n := countIssueTasks(t, issueID); n != 2 {
		t.Fatalf("confirmed quick action tasks = %d, want 2", n)
	}
}

// The confirmation policy defaults to OFF: an already-installed CLI or desktop
// client (which cannot send the header) keeps working exactly as before. This
// is the compatibility contract behind the user's decision to make CB-4 opt-in.
func TestCredentialSharingConfirmationDefaultOffAllowsLegacyClients(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-confirm-default-off", "deploy with $SHARE_TOKEN")
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")

	// Chat: no header, default policy → allowed.
	sessionID := createHandlerTestChatSessionInWorkspace(t, recvWS, agentID)
	sendReq := newRequest("POST", "/api/chat/sessions/"+sessionID+"/messages", map[string]any{"content": "hello"})
	sendReq = withURLParam(sendReq, "sessionId", sessionID)
	sendReq = withWorkspaceMemberContext(t, sendReq, recvWS)
	sendRec := httptest.NewRecorder()
	testHandler.SendChatMessage(sendRec, sendReq)
	if sendRec.Code != http.StatusCreated {
		t.Fatalf("default-off chat send: got %d %s, want 201", sendRec.Code, sendRec.Body.String())
	}

	// Comment @mention: no header, default policy → allowed.
	mentionIssue := dbfx.Issue(t, "default off mention", testutil.Cols{"workspace_id": recvWS})
	commentReq := newRequest("POST", "/api/issues/"+mentionIssue+"/comments", map[string]any{
		"content": "[@Agent](mention://agent/" + agentID + ") please review",
	})
	commentReq = withURLParam(commentReq, "id", mentionIssue)
	commentReq = withWorkspaceMemberContext(t, commentReq, recvWS)
	commentRec := httptest.NewRecorder()
	testHandler.CreateComment(commentRec, commentReq)
	if commentRec.Code != http.StatusCreated && commentRec.Code != http.StatusOK {
		t.Fatalf("default-off comment: got %d %s, want 201", commentRec.Code, commentRec.Body.String())
	}

	// Assign: no header, default policy → allowed.
	assignIssue := dbfx.Issue(t, "default off assign", testutil.Cols{"workspace_id": recvWS})
	assignReq := newRequest("PUT", "/api/issues/"+assignIssue, map[string]any{
		"assignee_type": "agent",
		"assignee_id":   agentID,
	})
	assignReq = withURLParam(assignReq, "id", assignIssue)
	assignReq = withWorkspaceMemberContext(t, assignReq, recvWS)
	assignRec := httptest.NewRecorder()
	testHandler.UpdateIssue(assignRec, assignReq)
	if assignRec.Code != http.StatusOK {
		t.Fatalf("default-off assign: got %d %s, want 200", assignRec.Code, assignRec.Body.String())
	}
	if n := countChatTasks(t, sessionID); n != 1 {
		t.Fatalf("default-off chat tasks = %d, want 1", n)
	}
	if n := countIssueTasks(t, assignIssue); n != 1 {
		t.Fatalf("default-off assign tasks = %d, want 1", n)
	}
}

// TestCredentialSharingAdmissionBeforeConfirmation is AC1 of spec AR-1: the
// confirmation gate asks the shared admission verdict FIRST, so an invocation
// the receiving workspace refuses answers the ordinary admission 403 — with or
// without the confirmation header — and never discloses the referenced variable
// names. Only an admitted caller can reach the 409.
//
// The preflight is exercised directly (the seam every interactive entry calls)
// because the entry-specific trigger resolution may already filter a refused
// target; the seam itself must not depend on that.
func TestCredentialSharingAdmissionBeforeConfirmation(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	wireVariables(t)

	states := []struct {
		name   string
		mutate string
		args   func(recvWS, agentID string) []any
	}{
		{
			name:   "policy-deny",
			mutate: `UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || jsonb_build_object('foreign_agent_policy', 'deny') WHERE id = $1`,
			args:   func(recvWS, _ string) []any { return []any{recvWS} },
		},
		{
			name:   "share-rejected",
			mutate: `UPDATE agent_workspace_share SET status = 'rejected' WHERE workspace_id = $1 AND agent_id = $2`,
			args:   func(recvWS, agentID string) []any { return []any{recvWS, agentID} },
		},
		{
			name:   "agent-archived",
			mutate: `UPDATE agent SET archived_at = now() WHERE id = $1`,
			args:   func(_, agentID string) []any { return []any{agentID} },
		},
	}
	for _, state := range states {
		t.Run(state.name, func(t *testing.T) {
			recvWS, agentID := seedConfirmationAgent(t, "cred-admission-"+strings.ReplaceAll(state.name, "-", ""), "deploy with $SHARE_TOKEN")
			requireCredentialSharingConfirmation(t, recvWS)
			setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
			if _, err := testPool.Exec(context.Background(), state.mutate, state.args(recvWS, agentID)...); err != nil {
				t.Fatalf("apply %s: %v", state.name, err)
			}
			agent, err := testHandler.Queries.GetAgent(context.Background(), util.MustParseUUID(agentID))
			if err != nil {
				t.Fatalf("load agent: %v", err)
			}
			for _, confirmed := range []bool{false, true} {
				req := newRequest(http.MethodPost, "/api/credential-gate-probe", nil)
				req = withWorkspaceMemberContext(t, req, recvWS)
				if confirmed {
					req.Header.Set(sharing.ConfirmationHeader, "1")
				}
				w := httptest.NewRecorder()
				if ok := testHandler.requireCredentialSharingConfirmation(w, req, agent, recvWS); ok {
					t.Fatalf("confirmed=%v: preflight allowed an agent the workspace refuses", confirmed)
				}
				if w.Code != http.StatusForbidden {
					t.Fatalf("confirmed=%v: status = %d %s, want 403 (admission first)", confirmed, w.Code, w.Body.String())
				}
				var body map[string]any
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode refusal: %v", err)
				}
				if _, has := body["names"]; has {
					t.Fatalf("confirmed=%v: admission refusal carries variable names: %s", confirmed, w.Body.String())
				}
				if body["reason_code"] != string(ReasonInvocationNotAllowed) {
					t.Fatalf("confirmed=%v: reason_code = %v, want %s", confirmed, body["reason_code"], ReasonInvocationNotAllowed)
				}
			}
		})
	}

	// The confirmation policy is irrelevant to the ORDER: with the default `off`
	// policy a refused agent must still answer 403 instead of being let through
	// because "nothing had to be confirmed".
	t.Run("policy-deny-with-confirmation-off", func(t *testing.T) {
		recvWS, agentID := seedConfirmationAgent(t, "cred-admission-deny-off", "deploy with $SHARE_TOKEN")
		setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
		if _, err := testPool.Exec(context.Background(),
			`UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || jsonb_build_object('foreign_agent_policy', 'deny') WHERE id = $1`,
			recvWS); err != nil {
			t.Fatalf("deny policy: %v", err)
		}
		agent, err := testHandler.Queries.GetAgent(context.Background(), util.MustParseUUID(agentID))
		if err != nil {
			t.Fatalf("load agent: %v", err)
		}
		req := newRequest(http.MethodPost, "/api/credential-gate-probe", nil)
		req = withWorkspaceMemberContext(t, req, recvWS)
		w := httptest.NewRecorder()
		if ok := testHandler.requireCredentialSharingConfirmation(w, req, agent, recvWS); ok {
			t.Fatal("policy-off deny was allowed through the gate")
		}
		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d %s, want 403", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), `"names"`) {
			t.Fatalf("deny refusal names variables: %s", w.Body.String())
		}
	})

	// The admitted path is unchanged: unconfirmed → 409 + names; confirmed →
	// the preflight passes and the interactive entry succeeds with one run.
	t.Run("admitted-required-then-confirmed", func(t *testing.T) {
		recvWS, agentID := seedConfirmationAgent(t, "cred-admission-allow", "deploy with $SHARE_TOKEN")
		requireCredentialSharingConfirmation(t, recvWS)
		setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
		agent, err := testHandler.Queries.GetAgent(context.Background(), util.MustParseUUID(agentID))
		if err != nil {
			t.Fatalf("load agent: %v", err)
		}

		req := newRequest(http.MethodPost, "/api/credential-gate-probe", nil)
		req = withWorkspaceMemberContext(t, req, recvWS)
		w := httptest.NewRecorder()
		if ok := testHandler.requireCredentialSharingConfirmation(w, req, agent, recvWS); ok {
			t.Fatal("unconfirmed admitted agent was allowed")
		}
		if w.Code != http.StatusConflict {
			t.Fatalf("unconfirmed status = %d %s, want 409", w.Code, w.Body.String())
		}
		var refusal struct {
			Code  string   `json:"code"`
			Names []string `json:"names"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &refusal); err != nil {
			t.Fatalf("decode refusal: %v", err)
		}
		if refusal.Code != credentialSharingConfirmationCode {
			t.Fatalf("code = %q, want %q", refusal.Code, credentialSharingConfirmationCode)
		}
		if len(refusal.Names) != 1 || refusal.Names[0] != "SHARE_TOKEN" {
			t.Fatalf("names = %v, want [SHARE_TOKEN]", refusal.Names)
		}

		confirmedReq := newRequest(http.MethodPost, "/api/credential-gate-probe", nil)
		confirmedReq = withWorkspaceMemberContext(t, confirmedReq, recvWS)
		confirmedReq.Header.Set(sharing.ConfirmationHeader, "1")
		if ok := testHandler.requireCredentialSharingConfirmation(httptest.NewRecorder(), confirmedReq, agent, recvWS); !ok {
			t.Fatal("confirmed preflight refused an admitted agent")
		}

		issueID := dbfx.Issue(t, "credential admission confirmed", testutil.Cols{"workspace_id": recvWS})
		commentReq := newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
			"content": "[@Agent](mention://agent/" + agentID + ") please review",
		})
		commentReq = withURLParam(commentReq, "id", issueID)
		commentReq = withWorkspaceMemberContext(t, commentReq, recvWS)
		commentReq.Header.Set(sharing.ConfirmationHeader, "1")
		commentW := httptest.NewRecorder()
		testHandler.CreateComment(commentW, commentReq)
		if commentW.Code != http.StatusCreated && commentW.Code != http.StatusOK {
			t.Fatalf("confirmed comment: got %d %s", commentW.Code, commentW.Body.String())
		}
		if n := countIssueTasks(t, issueID); n != 1 {
			t.Fatalf("confirmed comment tasks = %d, want 1", n)
		}
	})
}

func TestBatchSharedAssignmentSkipsInvisibleIssueBeforeConfirmation(t *testing.T) {
	wireVariables(t)
	recv, agent := seedConfirmationAgent(t, "hidden-batch", "use $HIDDEN_TOKEN")
	requireCredentialSharingConfirmation(t, recv)
	setConfirmationVariable(t, "HIDDEN_TOKEN", "value")
	project := dbfx.Project(t, "Hidden", testutil.Cols{"workspace_id": recv, "visibility": "private"})
	issue := dbfx.Issue(t, "Hidden", testutil.Cols{"workspace_id": recv, "project_id": project})
	for _, status := range []string{"active", "rejected"} {
		dbfx.Exec(t, "UPDATE agent_workspace_share SET status=$3 WHERE workspace_id=$1 AND agent_id=$2", recv, agent, status)
		req := withWorkspaceMemberContext(t, newRequest("PATCH", "/api/issues/batch", map[string]any{
			"issue_ids": []string{issue}, "updates": map[string]any{"assignee_type": "agent", "assignee_id": agent},
		}), recv)
		var out struct{ Results []struct{ Code string } }
		testutil.Call(t, testHandler.BatchUpdateIssues, req).Want(http.StatusOK).JSON(&out)
		if len(out.Results) != 1 || out.Results[0].Code != "not_found" || countIssueTasks(t, issue) != 0 {
			t.Fatalf("hidden issue affected %s share preflight: %+v", status, out)
		}
	}
}

// TestBatchAssignDeniedShareRefusedWithAdmission covers the entry where the
// confirmation preflight used to run BEFORE the per-issue assignee validation
// (issue.go: the batch preflight precedes validateAssigneePair): a refused
// shared agent produced a 409 with the referenced variable names, and the
// confirmed retry then skipped every issue silently. The admission-first order
// answers 403 with no names and writes nothing, with or without the header.
func TestBatchAssignDeniedShareRefusedWithAdmission(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-admission-batch", "work with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	first := dbfx.Issue(t, "batch admission denied 1", testutil.Cols{"workspace_id": recvWS})
	second := dbfx.Issue(t, "batch admission denied 2", testutil.Cols{"workspace_id": recvWS})
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent_workspace_share SET status = 'rejected' WHERE workspace_id = $1 AND agent_id = $2`,
		recvWS, agentID); err != nil {
		t.Fatalf("reject share: %v", err)
	}

	batch := func(confirm bool) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest("PATCH", "/api/issues/batch?workspace_id="+recvWS, map[string]any{
			"issue_ids": []string{first, second},
			"updates":   map[string]any{"assignee_type": "agent", "assignee_id": agentID},
		})
		req = withWorkspaceMemberContext(t, req, recvWS)
		if confirm {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		w := httptest.NewRecorder()
		testHandler.BatchUpdateIssues(w, req)
		return w
	}

	for _, confirm := range []bool{false, true} {
		w := batch(confirm)
		if w.Code != http.StatusForbidden {
			t.Fatalf("confirmed=%v: status = %d %s, want 403", confirm, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), `"names"`) {
			t.Fatalf("confirmed=%v: refusal names variables: %s", confirm, w.Body.String())
		}
	}
	for _, issueID := range []string{first, second} {
		issue, err := testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
		if err != nil {
			t.Fatalf("reload issue: %v", err)
		}
		if issue.AssigneeID.Valid {
			t.Fatalf("refused batch wrote assignee on %s", issueID)
		}
		if n := countIssueTasks(t, issueID); n != 0 {
			t.Fatalf("refused batch enqueued %d tasks on %s", n, issueID)
		}
	}
}

// TestEnqueueSeamAdmissionBeforeMissingVariables covers the enforcing half of
// the seam: the gate runs BEFORE the credential overlay, so a refused caller
// cannot learn the agent's referenced variable names from a missing-variable
// refusal either. Before the order fix the overlay failed first with
// `missing_variables` and named the variable.
func TestEnqueueSeamAdmissionBeforeMissingVariables(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	// The referenced variable is deliberately NOT configured for the initiator:
	// the overlay would fail with its name if it ran first.
	recvWS, agentID := seedConfirmationAgent(t, "cred-seam-order", "deploy with $NEVER_CONFIGURED")
	requireCredentialSharingConfirmation(t, recvWS)
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent_workspace_share SET status = 'rejected' WHERE workspace_id = $1 AND agent_id = $2`,
		recvWS, agentID); err != nil {
		t.Fatalf("reject share: %v", err)
	}
	sessionID := createHandlerTestChatSessionInWorkspace(t, recvWS, agentID)
	session, err := testHandler.Queries.GetChatSession(context.Background(), util.MustParseUUID(sessionID))
	if err != nil {
		t.Fatalf("load chat session: %v", err)
	}
	task, err := testHandler.TaskService.EnqueueChatTask(
		context.Background(), session, util.MustParseUUID(testUserID), false)
	if err == nil {
		t.Fatalf("refused share enqueued a task: %+v", task)
	}
	var notAllowed *service.CredentialSharingInvocationNotAllowedError
	if !errors.As(err, &notAllowed) {
		t.Fatalf("error = %v, want the admission refusal (not missing variables)", err)
	}
	if strings.Contains(err.Error(), "NEVER_CONFIGURED") {
		t.Fatalf("admission refusal leaked a variable name: %v", err)
	}
	if n := countChatTasks(t, sessionID); n != 0 {
		t.Fatalf("refused enqueue persisted %d tasks", n)
	}
}

// TestCredentialSharingConfirmationBeforeVariableAssembly locks the documented
// order of the two refusals when a shared agent references BOTH a name the
// initiator has a value for and one they do not: the confirmation gate runs
// before the credential overlay, so the first answer is 409 listing only the
// names that would actually be sent, and the confirmed retry answers 422 with
// the missing name. This is expected behaviour (spec boundary), not a bug.
func TestCredentialSharingConfirmationBeforeVariableAssembly(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-mixed-vars", "deploy with $SHARE_TOKEN and $OTHER_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	// Only one of the two referenced names has a usable value.
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	sessionID := createHandlerTestChatSessionInWorkspace(t, recvWS, agentID)

	send := func(confirm bool) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest("POST", "/api/chat/sessions/"+sessionID+"/messages", map[string]any{"content": "hello"})
		req = withURLParam(req, "sessionId", sessionID)
		req = withWorkspaceMemberContext(t, req, recvWS)
		if confirm {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		w := httptest.NewRecorder()
		testHandler.SendChatMessage(w, req)
		return w
	}

	w := send(false)
	if w.Code != http.StatusConflict {
		t.Fatalf("unconfirmed mixed refs: got %d %s, want 409", w.Code, w.Body.String())
	}
	var refusal struct {
		Code  string   `json:"code"`
		Names []string `json:"names"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &refusal); err != nil {
		t.Fatalf("decode refusal: %v", err)
	}
	if refusal.Code != credentialSharingConfirmationCode {
		t.Fatalf("code = %q", refusal.Code)
	}
	if len(refusal.Names) != 1 || refusal.Names[0] != "SHARE_TOKEN" {
		t.Fatalf("names = %v, want only the value-bearing [SHARE_TOKEN]", refusal.Names)
	}

	w = send(true)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("confirmed mixed refs: got %d %s, want 422 missing_variables", w.Code, w.Body.String())
	}
	var missing struct {
		Code       string   `json:"code"`
		ReasonCode string   `json:"reason_code"`
		Detail     []string `json:"detail"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &missing); err != nil {
		t.Fatalf("decode missing-variable refusal: %v", err)
	}
	if missing.Code != "agent_unavailable" || missing.ReasonCode != "missing_variables" {
		t.Fatalf("refusal = %+v", missing)
	}
	if len(missing.Detail) != 1 || missing.Detail[0] != "OTHER_TOKEN" {
		t.Fatalf("detail = %v, want [OTHER_TOKEN]", missing.Detail)
	}
	if n := countChatTasks(t, sessionID); n != 0 {
		t.Fatalf("mixed-refs send persisted %d tasks", n)
	}
}

// One user confirmation must be counted once even though an issue assign runs
// the gate twice: the handler preflights before writing, then the enqueue seam
// enforces it again. Before the seam owned the "confirmed" counter this path
// recorded two decisions for one click.
func TestCredentialConfirmationMetricCountsOneDecision(t *testing.T) {
	if testHandler == nil || testHandler.TaskService == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "cred-metric-once", "work with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, recvWS)
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	issueID := dbfx.Issue(t, "credential metric once", testutil.Cols{"workspace_id": recvWS})

	previous := testHandler.TaskService.Metrics
	metrics := obsmetrics.NewBusinessMetrics()
	testHandler.TaskService.Metrics = metrics
	t.Cleanup(func() { testHandler.TaskService.Metrics = previous })

	assign := func(confirm bool) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest(http.MethodPatch, "/api/issues/"+issueID, map[string]any{
			"assignee_type": "agent",
			"assignee_id":   agentID,
		})
		req = withURLParam(req, "id", issueID)
		req = withWorkspaceMemberContext(t, req, recvWS)
		if confirm {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		w := httptest.NewRecorder()
		testHandler.UpdateIssue(w, req)
		return w
	}

	if w := assign(false); w.Code != http.StatusConflict {
		t.Fatalf("unconfirmed assign: got %d %s, want 409", w.Code, w.Body.String())
	}
	if w := assign(true); w.Code != http.StatusOK {
		t.Fatalf("confirmed assign: got %d %s, want 200", w.Code, w.Body.String())
	}

	families := obsmetrics.GatherForTest(t, metrics)
	family := families["multica_sharing_credential_confirmation_total"]
	if family == nil {
		t.Fatal("confirmation counter was not registered")
	}
	got := map[string]float64{}
	for _, metric := range family.GetMetric() {
		for _, label := range metric.GetLabel() {
			if label.GetName() == "outcome" {
				got[label.GetValue()] = metric.GetCounter().GetValue()
			}
		}
	}
	if got["required"] != 1 {
		t.Fatalf("required counter = %v, want 1", got["required"])
	}
	if got["confirmed"] != 1 {
		t.Fatalf("confirmed counter = %v, want 1 (one click, two gate evaluations)", got["confirmed"])
	}
}

func TestAgentQuestionSharedConfirmationBeforeAnswer(t *testing.T) {
	wireVariables(t)
	ws, agent := seedConfirmationAgent(t, "cred-question", "use $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, ws)
	setConfirmationVariable(t, "SHARE_TOKEN", "synthetic-test-value")
	var publisher, runtimeID string
	dbfx.QueryRow(t, "SELECT workspace_id,runtime_id FROM agent WHERE id=$1", agent).Scan(&publisher, &runtimeID)
	dbfx.Exec(t, "UPDATE agent_runtime SET daemon_id='shared-question' WHERE id=$1", runtimeID)
	issue := dbfx.Issue(t, "Shared question", testutil.Cols{"workspace_id": ws})
	payload, err := json.Marshal(exportQuestionBody("")["question"])
	if err != nil {
		t.Fatal(err)
	}
	question := dbfx.Comment(t, issue, "Which orders?", testutil.Cols{"workspace_id": ws, "author_id": agent, "author_type": "agent", "question": payload})
	dbfx.Cleanup(t, "DELETE FROM comment_delivery_obligation WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1 AND parent_id=$2", issue, question)
	answer := func(confirmed bool) *testutil.Response {
		req := newRequest(http.MethodPost, "/api/comments/"+question+"/question-answer", map[string]any{"answers": []map[string]any{{"question_id": "scope", "option_ids": []string{"filtered"}}}})
		if confirmed {
			req.Header.Set(sharing.ConfirmationHeader, "1")
		}
		return testutil.Call(t, testHandler.AnswerCommentQuestion, withWorkspaceMemberContext(t, withURLParam(req, "commentId", question), ws))
	}
	var refusal struct {
		Code string `json:"code"`
	}
	answer(false).Want(http.StatusConflict).JSON(&refusal)
	if refusal.Code != credentialSharingConfirmationCode || countComments(t, issue) != 1 || countIssueTasks(t, issue) != 0 {
		t.Fatal("credential confirmation must precede all writes")
	}
	var res AnswerCommentQuestionResponse
	answer(true).Want(http.StatusCreated).JSON(&res)
	if !res.AgentStarted || questionTaskCount(t, issue, agent) != 1 {
		t.Fatal("confirmed reply should start exactly the asking agent")
	}
	_, overlay := issueTaskWithOverlay(t, issue)
	values, err := testHandler.Variables.OpenOverlay(overlay)
	if err != nil || values["SHARE_TOKEN"] != "synthetic-test-value" {
		t.Fatal("the confirmed run is missing the sender's variable")
	}
	var claim struct {
		Task *AgentTaskResponse `json:"task"`
	}
	claimForPolicyTest(t, publisher, runtimeID, "shared-question").Want(http.StatusOK).JSON(&claim)
	if claim.Task == nil || claim.Task.WorkspaceID != ws || claim.Task.TriggerCommentContent == "" || !strings.Contains(claim.Task.TriggerCommentContent, "Current filter") {
		t.Fatal("publisher runtime must receive the receiver's answer")
	}
}

func TestNoStartSharedAssignmentDoesNotRequestUnusedCredentials(t *testing.T) {
	wireVariables(t)
	ws, agent := seedConfirmationAgent(t, "cred-no-start", "use $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, ws)
	setConfirmationVariable(t, "SHARE_TOKEN", "synthetic-test-value")
	req := newRequest(http.MethodPost, "/api/issues", map[string]any{"title": "Assign without dispatch", "status": "todo", "assignee_type": "agent", "assignee_id": agent, "suppress_run": true})
	var out IssueResponse
	testutil.Call(t, testHandler.CreateIssue, withWorkspaceMemberContext(t, req, ws)).Want(http.StatusCreated).JSON(&out)
	dbfx.Cleanup(t, "DELETE FROM issue WHERE id=$1", out.ID)
	if out.AssigneeID == nil || *out.AssigneeID != agent || countIssueTasks(t, out.ID) != 0 {
		t.Fatal("expected assignment without starting a run")
	}
}

// The generic retry queue proves the identity and content of a comment, not
// consent to send credentials. Never infer the latter from a durable row alone.
func TestSharedCommentReplayDoesNotInferCredentialConsent(t *testing.T) {
	wireVariables(t)
	ws, agent := seedConfirmationAgent(t, "cred-replay", "review with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, ws)
	setConfirmationVariable(t, "SHARE_TOKEN", "synthetic-test-value")
	issue := dbfx.Issue(t, "Shared replay", testutil.Cols{"workspace_id": ws})
	comment := dbfx.Comment(t, issue, "[@Agent](mention://agent/"+agent+") review", testutil.Cols{"workspace_id": ws})
	dbfx.Cleanup(t, "DELETE FROM comment_delivery_obligation WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
	ctx := t.Context()
	row, err := testHandler.Queries.UpsertCommentDeliveryObligation(ctx, commentDeliveryAdmissionForTest(t, db.UpsertCommentDeliveryObligationParams{
		WorkspaceID: parseUUID(ws), CommentID: parseUUID(comment), AgentID: parseUUID(agent),
	}))
	if err != nil {
		t.Fatal(err)
	}
	leased, err := testHandler.Queries.TryClaimCommentDeliveryObligation(ctx, db.TryClaimCommentDeliveryObligationParams{WorkspaceID: row.WorkspaceID, CommentID: row.CommentID, AgentID: row.AgentID, CommentRevision: row.CommentRevision})
	if err != nil {
		t.Fatal(err)
	}
	if err := testHandler.drainCommentDeliveryObligation(ctx, leased); err != nil {
		t.Fatal(err)
	}
	if countIssueTasks(t, issue) != 0 {
		t.Fatal("a replay without authorization disclosed credentials")
	}
}

func TestSharedCommentDrainsConfirmedInputAfterBusyRun(t *testing.T) {
	wireVariables(t)
	ws, agent := seedConfirmationAgent(t, "cred-busy-replay", "review with $SHARE_TOKEN")
	requireCredentialSharingConfirmation(t, ws)
	setConfirmationVariable(t, "SHARE_TOKEN", "synthetic-test-value")
	issue := dbfx.Issue(t, "Shared replay", testutil.Cols{"workspace_id": ws, "status": "in_progress", "assignee_type": "agent", "assignee_id": agent})
	first := dbfx.Comment(t, issue, "Busy run", testutil.Cols{"workspace_id": ws})
	var publisher, runtimeID string
	dbfx.QueryRow(t, "SELECT workspace_id,runtime_id FROM agent WHERE id=$1", agent).Scan(&publisher, &runtimeID)
	dbfx.Exec(t, "UPDATE agent_runtime SET daemon_id='busy-replay' WHERE id=$1", runtimeID)
	active := dbfx.Task(t, agent, testutil.Cols{"workspace_id": ws, "runtime_id": runtimeID, "issue_id": issue, "trigger_comment_id": first, "originator_user_id": testUserID, "initiator_user_id": testUserID, "accountable_user_id": testUserID, "status": "dispatched", "dispatched_at": testutil.Raw("now()")})
	dbfx.Cleanup(t, "DELETE FROM comment_delivery_obligation WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1 AND parent_id=$2", issue, first)
	req := newRequest(http.MethodPost, "/api/issues/"+issue+"/comments", map[string]any{"content": "[@Agent](mention://agent/" + agent + ") review this next", "parent_id": first})
	req.Header.Set(sharing.ConfirmationHeader, "1")
	var out CommentResponse
	testutil.Call(t, testHandler.CreateComment, withWorkspaceMemberContext(t, withURLParam(req, "id", issue), ws)).Want(http.StatusCreated).JSON(&out)
	if len(out.TriggerOutcomes) != 1 || out.TriggerOutcomes[0].Status != DispatchDeferred || countIssueTasks(t, issue) != 1 {
		t.Fatalf("expected a single pending obligation, got %+v", out.TriggerOutcomes)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now(),delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1", active)
	ctx := t.Context()
	// A pin bumps only the metadata revision. Re-admitting the same text must
	// neither replace the original sender nor discard their confirmation.
	dbfx.Exec(t, "UPDATE comment SET revision=revision+1 WHERE id=$1", out.ID)
	row, err := testHandler.Queries.UpsertCommentDeliveryObligation(ctx, commentDeliveryAdmissionForTest(t, db.UpsertCommentDeliveryObligationParams{
		WorkspaceID: parseUUID(ws), CommentID: parseUUID(out.ID), AgentID: parseUUID(agent),
	}))
	if err != nil || row.CommentRevision != out.Revision || len(row.SeeyonCredentialConsent) != 64 {
		t.Fatalf("metadata change lost original consent: %v", err)
	}
	drain := func() {
		t.Helper()
		leased, err := testHandler.Queries.TryClaimCommentDeliveryObligation(ctx, db.TryClaimCommentDeliveryObligationParams{WorkspaceID: row.WorkspaceID, CommentID: row.CommentID, AgentID: row.AgentID, CommentRevision: row.CommentRevision})
		if err != nil {
			t.Fatal(err)
		}
		if err := testHandler.drainCommentDeliveryObligation(ctx, leased); err != nil {
			t.Fatal(err)
		}
	}
	setConfirmationVariable(t, "OTHER_TOKEN", "new-test-value")
	dbfx.Exec(t, "UPDATE agent SET instructions='also use $OTHER_TOKEN and $SHARE_TOKEN' WHERE id=$1", agent)
	drain()
	if countIssueTasks(t, issue) != 1 {
		t.Fatal("a new variable was never approved for delivery")
	}
	dbfx.Exec(t, "UPDATE agent SET instructions='review with $SHARE_TOKEN' WHERE id=$1", agent)
	drain()
	drain()
	if countIssueTasks(t, issue) != 2 {
		t.Fatal("confirmed obligation not delivered after busy run")
	}
	_, overlay := issueTaskWithOverlay(t, issue)
	values, err := testHandler.Variables.OpenOverlay(overlay)
	if err != nil || values["SHARE_TOKEN"] != "synthetic-test-value" {
		t.Fatal("confirmed retry lost sender's credential")
	}

	var claim struct {
		Task *AgentTaskResponse `json:"task"`
	}
	claimForPolicyTest(t, publisher, runtimeID, "busy-replay").Want(http.StatusOK).JSON(&claim)
	if claim.Task == nil || claim.Task.WorkspaceID != ws || !strings.Contains(claim.Task.TriggerCommentContent, "review this next") {
		t.Fatal("confirmed follow-up was not delivered to the publisher runtime")
	}
}
