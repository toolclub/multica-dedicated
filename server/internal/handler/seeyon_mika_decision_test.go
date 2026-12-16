package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestMikaDecisionBypassesRunningChatSupplement(t *testing.T) {
	chat, running, agent := newChatSupplementFixture(t, true)
	markAsMika(t, agent)
	message := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "assistant", "content": "Choose", "quick_actions": []byte(`[{"label":"Approve","prompt":"Approve","decision":true},{"label":"Revise","prompt":"Revise","decision":true}]`)})
	sent := sendChatGuidance(t, chat, map[string]any{"steer": true, "content": "Approve", "decision_message_id": message})
	if !sent.Queued || sent.Steered || sent.TaskID == running {
		t.Fatalf("decision attached to older turn: %+v", sent)
	}
}

func TestSendChatMessage_MikaDecision(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agent := markAsMika(t, createHandlerTestAgent(t, "Mika decision", []byte("[]")))
	session := createHandlerTestChatSession(t, agent)
	cleanupSessionTasks(t, session)
	card := func(chat string) string {
		return dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "assistant", "content": "如何处理？", "quick_actions": []byte(`[{"label":"退回前端","prompt":"退回前端","decision":true},{"label":"改后端","prompt":"改后端","decision":true}]`)})
	}
	request := func(source, label string) *http.Request {
		body := map[string]string{"content": label}
		if source != "" {
			body["decision_message_id"] = source
		}
		req := newRequest("POST", "/api/chat/sessions/"+session+"/messages", body)
		return withChatTestWorkspaceCtx(t, withURLParam(req, "sessionId", session))
	}
	resolved := func(req *http.Request) {
		t.Helper()
		var body map[string]any
		testutil.Call(t, testHandler.SendChatMessage, req).Want(http.StatusOK).JSON(&body)
		if len(body) != 1 || body["decision_resolved"] != true {
			t.Fatalf("unexpected response %v", body)
		}
	}
	other := createHandlerTestChatSession(t, agent)
	foreign := card(other)
	previous := card(session)
	current := card(session)
	resolved(request(foreign, "改后端"))
	resolved(request(previous, "改后端"))
	resolved(request(current, "改后端并部署"))
	if countSessionTasks(t, session) != 0 {
		t.Fatal("stale or mismatched choices queued work")
	}

	// Both devices saw the same decision before either request was sent.
	start := make(chan struct{})
	replies := make(chan *testutil.Response, 2)
	for _, answer := range []string{"退回前端", "改后端"} {
		req := request(current, answer)
		go func() { <-start; replies <- testutil.Call(t, testHandler.SendChatMessage, req) }()
	}
	close(start)
	first, second := <-replies, <-replies
	if second.Code == http.StatusCreated {
		first, second = second, first
	}
	var sent SendChatMessageResponse
	first.Want(http.StatusCreated).JSON(&sent)
	var duplicate map[string]any
	second.Want(http.StatusOK).JSON(&duplicate)
	if len(duplicate) != 1 || duplicate["decision_resolved"] != true || sent.TaskID == "" || sent.MessageID == "" {
		t.Fatalf("bad winner/duplicate responses: %v %v", sent, duplicate)
	}
	resolved(request(current, "退回前端"))
	var users int
	if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM chat_message WHERE chat_session_id=$1 AND role='user'", session).Scan(&users); err != nil || users != 1 || countSessionTasks(t, session) != 1 {
		t.Fatalf("expected one message and task: users=%d err=%v", users, err)
	}

	// Ordinary replies are never deduplicated, including behind an active task.
	testutil.Call(t, testHandler.SendChatMessage, request("", "改后端")).Want(http.StatusCreated)
	fresh := card(session)
	var queued SendChatMessageResponse
	testutil.Call(t, testHandler.SendChatMessage, request(fresh, "改后端")).Want(http.StatusCreated).JSON(&queued)
	if !queued.Queued {
		t.Fatal("first reply to current decision should queue behind existing work")
	}
	resolved(request(fresh, "退回前端"))
	if countSessionTasks(t, session) != 3 {
		t.Fatal("duplicate behind a running task or lost ordinary text")
	}
}
