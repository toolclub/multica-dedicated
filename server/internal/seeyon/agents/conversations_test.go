package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func conversationFixture(t *testing.T) (*PlatformHost, *testutil.Fixture, Actor, Operation) {
	h, fx, a, rt, daemon := hostFixture(t)
	h.Tasks = service.NewTaskService(h.Queries, h.Store.Pool, nil, events.New())
	agent := fx.Agent(t, "conversation helper", rt, testutil.Cols{"runtime_mode": "local"})
	session := fx.ChatSession(t, agent, testutil.Cols{"runtime_id": rt})
	task := fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "chat_session_id": session, "status": "running", "originator_user_id": a.UserID, "initiator_user_id": a.UserID, "accountable_user_id": a.UserID})
	op := Operation{ID: NewID(), OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, Kind: "install", State: "running", Attempt: 1, SessionID: session, TaskID: task, Selection: Selection{WorkspaceID: a.WorkspaceID, RuntimeID: rt, FullAccess: true, Root: "/work/plaza-test", RequestKey: NewID()}, Context: Context{ExecutorID: agent, Provider: "codex", DaemonID: daemon}}
	if _, _, err := h.Store.CreateOperation(context.Background(), op); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = h.Store.Pool.Exec(ctx, `DELETE FROM seeyon_agent_conversation_message WHERE operation_id=$1`, op.ID)
		_, _ = h.Store.Pool.Exec(ctx, `DELETE FROM seeyon_agent_conversation WHERE operation_id=$1`, op.ID)
		_, _ = h.Store.Pool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id=$1`, session)
		_, _ = h.Store.Pool.Exec(ctx, `DELETE FROM agent_task_queue WHERE chat_session_id=$1`, session)
	})
	return h, fx, a, op
}
func TestConversationSendDuringRunQueuesWithoutReplacingWorker(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	ctx := context.Background()
	req := ConversationMessageRequest{Content: "Please report which stage is currently running.", RequestKey: NewID()}
	sent, err := h.SendConversation(ctx, a, op, op.SessionID, req)
	if err != nil {
		t.Fatal(err)
	}
	if !sent.Queued || sent.ResponseOnly || sent.TaskID == op.TaskID || sent.MessageID == "" {
		t.Fatalf("unexpected send %+v", sent)
	}
	current, err := h.Store.Operation(ctx, op.ID)
	if err != nil || current.TaskID != op.TaskID {
		t.Fatal("queued message replaced active worker")
	}
	worker := Actor{UserID: a.UserID, WorkspaceID: a.WorkspaceID, TaskID: op.TaskID, AgentID: op.Context.ExecutorID}
	if err = h.AuthorizeWorker(ctx, worker, current); err != nil {
		t.Fatal("live worker lost credentials", err)
	}
	duplicate, err := h.SendConversation(ctx, a, op, op.SessionID, req)
	if err != nil || duplicate.MessageID != sent.MessageID {
		t.Fatal("send replay was not idempotent")
	}
	req.Content = "different"
	if _, err = h.SendConversation(ctx, a, op, op.SessionID, req); err == nil {
		t.Fatal("request key reused for other content")
	}
	if _, err = h.Store.ResolveDispatch(ctx, sent.TaskID, op.SessionID, op.Context.ExecutorID, op.Selection.RuntimeID, op.Context.DaemonID, a.UserID, a.UserID); err == nil {
		t.Fatal("successor adopted while prior worker running")
	}
	fx.Exec(t, `UPDATE agent_task_queue SET status='completed' WHERE id=$1`, op.TaskID)
	fx.Exec(t, `UPDATE agent_task_queue SET status='dispatched' WHERE id=$1`, sent.TaskID)
	if status, err := h.TaskStatus(ctx, op); err != nil || status != "queued" {
		t.Fatalf("pending successor incorrectly ends operation %s %v", status, err)
	}
	dispatch, err := h.Store.ResolveDispatch(ctx, sent.TaskID, op.SessionID, op.Context.ExecutorID, op.Selection.RuntimeID, op.Context.DaemonID, a.UserID, a.UserID)
	if err != nil || !dispatch.FullAccess || dispatch.ResponseOnly {
		t.Fatalf("adopt %+v %v", dispatch, err)
	}
	current, _ = h.Store.Operation(ctx, op.ID)
	if current.TaskID != sent.TaskID {
		t.Fatal("admitted successor not bound")
	}
	worker.TaskID = sent.TaskID
	if err = h.AuthorizeWorker(ctx, worker, current); err != nil {
		t.Fatal(err)
	}
	op.State = "failed"
	if err = h.Store.UpdateOperation(ctx, op, "running"); err == nil {
		t.Fatal("old authenticated worker overwrote successor binding")
	}
}
func TestAcceptedConversationAfterOperationClosureIsResponseOnly(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	ctx := context.Background()
	sent, err := h.SendConversation(ctx, a, op, op.SessionID, ConversationMessageRequest{Content: "Explain the result.", RequestKey: NewID()})
	if err != nil {
		t.Fatal(err)
	}
	op.State = "awaiting_review"
	if err = h.Store.UpdateOperation(ctx, op, "running"); err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE agent_task_queue SET status='completed' WHERE id=$1`, op.TaskID)
	dispatch, err := h.Store.ResolveDispatch(ctx, sent.TaskID, op.SessionID, op.Context.ExecutorID, op.Selection.RuntimeID, op.Context.DaemonID, a.UserID, a.UserID)
	if err != nil || !dispatch.ResponseOnly || dispatch.FullAccess || dispatch.LocalRoot != "" {
		t.Fatalf("closed followup %+v %v", dispatch, err)
	}
	current, _ := h.Store.Operation(ctx, op.ID)
	if current.State != "awaiting_review" || current.TaskID != op.TaskID {
		t.Fatal("conversation reopened closed operation")
	}
	worker := Actor{UserID: a.UserID, WorkspaceID: a.WorkspaceID, AgentID: op.Context.ExecutorID, TaskID: sent.TaskID}
	if h.AuthorizeWorker(ctx, worker, current) == nil {
		t.Fatal("response-only task received worker privileges")
	}
	next, err := h.SendConversation(ctx, a, current, op.SessionID, ConversationMessageRequest{Content: "Why did the preview omit a file?", RequestKey: NewID()})
	if err != nil || !next.ResponseOnly {
		t.Fatalf("terminal explanation %v", err)
	}
}

func TestCompletedInstallationFollowupUsesPersistedReceiptInsteadOfStoppedChat(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	ctx := context.Background()
	const composeVersion = "2026.09.30.2"
	op.State = "completed"
	op.Stage = "complete"
	op.AgentID = NewID()
	receipt := Receipt{OperationID: op.ID, WorkspaceStatus: "ready", ComposeVersion: composeVersion, Doctor: DoctorReceipt{Status: "passed", Checks: 41}, ResolvedRoot: "/Users/fixture/private-workspace"}
	op.Receipt, _ = json.Marshal(receipt)
	if err := h.Store.UpdateOperation(ctx, op, "running"); err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE agent_task_queue SET status='cancelled' WHERE id=$1`, op.TaskID)
	sent, err := h.SendConversation(ctx, a, op, op.SessionID, ConversationMessageRequest{Content: "Did the assembly and doctor complete?", RequestKey: NewID()})
	if err != nil || !sent.ResponseOnly {
		t.Fatalf("closed followup: %+v %v", sent, err)
	}
	dispatch, err := h.Store.ResolveDispatch(ctx, sent.TaskID, op.SessionID, op.Context.ExecutorID, op.Selection.RuntimeID, op.Context.DaemonID, a.UserID, a.UserID)
	if err != nil || !dispatch.ResponseOnly || dispatch.FullAccess {
		t.Fatalf("response-only dispatch: %+v %v", dispatch, err)
	}
	for _, fact := range []string{"state=completed", "compose_version=" + composeVersion, "doctor=passed (41 checks)", "Registered agent ID: " + op.AgentID} {
		if !strings.Contains(dispatch.OperationSummary, fact) {
			t.Fatalf("missing authoritative result %q: %s", fact, dispatch.OperationSummary)
		}
	}
	if strings.Contains(dispatch.OperationSummary, receipt.ResolvedRoot) {
		t.Fatal("diagnostic summary exposed recipient's private absolute path")
	}
}
func TestConversationHistorySurvivesRetryAndCannotCrossWorkspace(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	ctx := context.Background()
	op.State = "failed"
	if err := h.Store.UpdateOperation(ctx, op, "running"); err != nil {
		t.Fatal(err)
	}
	oldSession := op.SessionID
	nextSession := fx.ChatSession(t, op.Context.ExecutorID, testutil.Cols{"runtime_id": op.Selection.RuntimeID})
	op.State = "pending"
	op.Attempt++
	op.SessionID = nextSession
	op.TaskID = ""
	if err := h.Store.UpdateOperation(ctx, op, "failed"); err != nil {
		t.Fatal(err)
	}
	items, err := h.Conversations(ctx, a, op)
	if err != nil || len(items) != 2 || items[0].SessionID != oldSession || items[0].CanSend || !items[1].Current {
		t.Fatalf("history %+v %v", items, err)
	}
	if _, err = h.SendConversation(ctx, a, op, oldSession, ConversationMessageRequest{Content: "old", RequestKey: NewID()}); err == nil {
		t.Fatal("old attempt writable")
	}
	foreign := a
	foreign.WorkspaceID = NewID()
	foreign.WorkspaceAdmin = true
	if _, err = h.Conversations(ctx, foreign, op); err == nil {
		t.Fatal("owner/admin crossed workspace")
	}
	if _, err = h.Store.ResolveDispatch(ctx, NewID(), oldSession, op.Context.ExecutorID, op.Selection.RuntimeID, op.Context.DaemonID, a.UserID, a.UserID); err == nil {
		t.Fatal("old attempt fell through to ordinary dispatch")
	}
}
func TestConversationCancellationSerializesAdmissionAndStopsQueuedTurns(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sent, err := h.SendConversation(ctx, a, op, op.SessionID, ConversationMessageRequest{Content: "Explain progress", RequestKey: NewID()})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.Cancel(ctx, a, op); err != nil {
		t.Fatal(err)
	}
	var status string
	fx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, sent.TaskID).Scan(&status)
	if status != "cancelled" {
		t.Fatalf("queued task survived cancellation %s", status)
	}
	current, _ := h.Store.Operation(ctx, op.ID)
	if current.State != "cancelled" {
		t.Fatal("cancel operation state not fenced")
	}
	follow, err := h.SendConversation(ctx, a, current, op.SessionID, ConversationMessageRequest{Content: "Why was it cancelled?", RequestKey: NewID()})
	if err != nil || !follow.ResponseOnly {
		t.Fatalf("cancellation explanation %v", err)
	}
}
func TestConversationRejectsUnadmittedAndUnstoppedTask(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	ctx := context.Background()
	foreign := fx.Task(t, op.Context.ExecutorID, testutil.Cols{"chat_session_id": op.SessionID, "runtime_id": op.Selection.RuntimeID, "status": "queued", "originator_user_id": a.UserID, "accountable_user_id": a.UserID})
	if _, err := h.Store.ResolveDispatch(ctx, foreign, op.SessionID, op.Context.ExecutorID, op.Selection.RuntimeID, op.Context.DaemonID, a.UserID, a.UserID); err == nil {
		t.Fatal("arbitrary session task adopted")
	}
	sent, err := h.SendConversation(ctx, a, op, op.SessionID, ConversationMessageRequest{Content: "Continue once stopped", RequestKey: NewID()})
	if err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE agent_task_queue SET status='cancelled',dispatched_at=now(),ldap_stop_ack_at=NULL WHERE id=$1`, op.TaskID)
	if _, err = h.Store.ResolveDispatch(ctx, sent.TaskID, op.SessionID, op.Context.ExecutorID, op.Selection.RuntimeID, op.Context.DaemonID, a.UserID, a.UserID); err == nil {
		t.Fatal("successor ignored missing LDAP stop receipt")
	}
}

func conversationCall(t *testing.T, h *PlatformHost, a Actor, method, url string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, url, bytes.NewReader(raw))
	r.Header.Set("X-User-ID", a.UserID)
	r.Header.Set("X-Workspace-ID", a.WorkspaceID)
	w := httptest.NewRecorder()
	(&Service{Store: h.Store, Host: h}).Router().ServeHTTP(w, r)
	return w
}
func TestConversationHTTPAuthorizationAndInputContract(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	base := "/operations/" + op.ID + "/conversations"
	requireCode(t, conversationCall(t, h, a, "GET", base, nil), 200)
	req := ConversationMessageRequest{Content: "Explain progress", RequestKey: NewID()}
	w := conversationCall(t, h, a, "POST", base+"/"+op.SessionID+"/messages", req)
	requireCode(t, w, 201)
	var result ConversationMessageResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.MessageID == "" || !result.SupportsQueue || !result.Queued {
		t.Fatalf("message contract %+v %v", result, err)
	}
	for _, bad := range []ConversationMessageRequest{{Content: "message"}, {Content: " ", RequestKey: NewID()}, {Content: "\x00", RequestKey: NewID()}} {
		requireCode(t, conversationCall(t, h, a, "POST", base+"/"+op.SessionID+"/messages", bad), 400)
	}
	requireCode(t, conversationCall(t, h, a, "POST", base+"/"+NewID()+"/messages", req), 409)
	admin := a
	admin.UserID = fx.User(t, "Admin", "admin-"+NewID()+"@example.test")
	fx.Member(t, a.WorkspaceID, admin.UserID, "admin")
	requireCode(t, conversationCall(t, h, admin, "GET", base, nil), 404)
	requireCode(t, conversationCall(t, h, admin, "POST", base+"/"+op.SessionID+"/messages", req), 404)
	foreign := a
	foreign.WorkspaceID = fx.Workspace(t, "Other", "other-"+NewID())
	fx.Member(t, foreign.WorkspaceID, a.UserID, "owner")
	requireCode(t, conversationCall(t, h, foreign, "GET", base, nil), 404)
}
func TestConversationSendFlagsReflectUnavailableRuntimeAndSession(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	ctx := context.Background()
	items, err := h.Conversations(ctx, a, op)
	if err != nil || len(items) != 1 || !items[0].CanSend {
		t.Fatalf("ready conversation %+v %v", items, err)
	}
	fx.Exec(t, `UPDATE chat_session SET status='archived' WHERE id=$1`, op.SessionID)
	items, err = h.Conversations(ctx, a, op)
	if err != nil || items[0].CanSend || items[0].BlockedReason != "conversation_binding_changed" {
		t.Fatal("archived conversation advertised writable")
	}
	if _, err = h.SendConversation(ctx, a, op, op.SessionID, ConversationMessageRequest{Content: "message", RequestKey: NewID()}); err == nil {
		t.Fatal("archived conversation accepted a turn")
	}
	fx.Exec(t, `UPDATE chat_session SET status='active' WHERE id=$1`, op.SessionID)
	h.CanInvoke = func(context.Context, db.Agent, string, string) bool { return false }
	items, err = h.Conversations(ctx, a, op)
	if err != nil || items[0].CanSend || items[0].BlockedReason != "helper_not_available" {
		t.Fatal("revoked helper advertised writable")
	}
	fx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, op.Selection.RuntimeID)
	if _, err = h.SendConversation(ctx, a, op, op.SessionID, ConversationMessageRequest{Content: "message", RequestKey: NewID()}); err == nil {
		t.Fatal("offline runtime accepted operation turn")
	}
}
func TestInitialDispatchRequiresExactPlatformKickoff(t *testing.T) {
	h, fx, a, base := conversationFixture(t)
	ctx := context.Background()
	session := fx.ChatSession(t, base.Context.ExecutorID, testutil.Cols{"runtime_id": base.Selection.RuntimeID})
	op := base
	op.ID = NewID()
	op.State = "pending"
	op.SessionID = session
	op.TaskID = ""
	op.Selection.RequestKey = NewID()
	if _, _, err := h.Store.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM seeyon_agent_conversation WHERE operation_id=$1`, op.ID)
	fx.Cleanup(t, `DELETE FROM chat_message WHERE chat_session_id=$1`, session)
	fx.Cleanup(t, `DELETE FROM agent_task_queue WHERE chat_session_id=$1`, session)
	forged := fx.Task(t, op.Context.ExecutorID, testutil.Cols{"runtime_id": op.Selection.RuntimeID, "chat_session_id": session, "status": "queued", "originator_user_id": a.UserID, "accountable_user_id": a.UserID})
	if _, err := h.Store.ResolveDispatch(ctx, forged, session, op.Context.ExecutorID, op.Selection.RuntimeID, op.Context.DaemonID, a.UserID, a.UserID); err == nil {
		t.Fatal("initial arbitrary session task accepted")
	}
	r := httptest.NewRequest("POST", "/", nil)
	ref, err := h.StartOperation(r, a, op, operationPrompt(op))
	if err != nil {
		t.Fatal(err)
	}
	d, err := h.Store.ResolveDispatch(ctx, ref.TaskID, session, op.Context.ExecutorID, op.Selection.RuntimeID, op.Context.DaemonID, a.UserID, a.UserID)
	if err != nil || !d.FullAccess {
		t.Fatalf("platform kickoff refused %+v %v", d, err)
	}
	saved, _ := h.Store.Operation(ctx, op.ID)
	if saved.TaskID != ref.TaskID {
		t.Fatal("initial task binding not persisted")
	}
}

type pausedChatTransaction struct {
	pool    *pgxpool.Pool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *pausedChatTransaction) Begin(ctx context.Context) (pgx.Tx, error) {
	p.once.Do(func() {
		close(p.entered)
		select {
		case <-p.release:
		case <-ctx.Done():
		}
	})
	return p.pool.Begin(ctx)
}
func TestConversationSendCancelRaceCannotLeaveOperationalSuccessor(t *testing.T) {
	h, fx, a, op := conversationFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gate := &pausedChatTransaction{pool: h.Store.Pool, entered: make(chan struct{}), release: make(chan struct{})}
	h.Tasks.TxStarter = gate
	type outcome struct {
		sent ConversationMessageResult
		err  error
	}
	sentCh := make(chan outcome, 1)
	go func() {
		sent, err := h.SendConversation(ctx, a, op, op.SessionID, ConversationMessageRequest{Content: "Tell me progress", RequestKey: NewID()})
		sentCh <- outcome{sent, err}
	}()
	select {
	case <-gate.entered:
	case <-ctx.Done():
		t.Fatal("send did not reach guarded transaction")
	}
	cancelCh := make(chan error, 1)
	go func() { cancelCh <- h.Cancel(ctx, a, op) }()
	close(gate.release)
	out := <-sentCh
	if out.err != nil {
		t.Fatal(out.err)
	}
	if err := <-cancelCh; err != nil {
		t.Fatal(err)
	}
	var status string
	fx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, out.sent.TaskID).Scan(&status)
	if status != "cancelled" {
		t.Fatal("cancellation lost concurrent successor", status)
	}
	current, _ := h.Store.Operation(ctx, op.ID)
	if current.State != "cancelled" {
		t.Fatal("operation reopened in race")
	}
}
func TestConversationUnavailableServiceDisablesComposer(t *testing.T) {
	h, _, a, op := conversationFixture(t)
	h.Tasks = nil
	items, err := h.Conversations(context.Background(), a, op)
	if err != nil || len(items) != 1 || items[0].CanSend || items[0].BlockedReason != "conversation_unavailable" {
		t.Fatalf("unavailable composer %+v %v", items, err)
	}
	if _, err = h.SendConversation(context.Background(), a, op, op.SessionID, ConversationMessageRequest{Content: "hello", RequestKey: NewID()}); err == nil {
		t.Fatal("missing service accepted message")
	}
}
