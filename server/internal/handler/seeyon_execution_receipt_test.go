package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/executionlease"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type executionReceiptFixture struct {
	h       *Handler
	f       *testutil.Fixture
	router  http.Handler
	task    db.AgentTaskQueue
	user    LoginResponse
	control string
	epoch   string
}

func executionReceiptTest(t *testing.T) executionReceiptFixture {
	t.Helper()
	h, d, f := ldapTestHandler(t)
	user := ldapEmployee(t, h, d, f, "receipt-"+uuid.NewString())
	f.UserID = user.User.ID
	f.WorkspaceID = f.Workspace(t, "Execution receipts", uuid.NewString())
	f.Member(t, f.WorkspaceID, f.UserID, "owner")
	runtimeID := f.Runtime(t, "Receipt test runtime")
	agentID := f.Agent(t, "Receipt test agent", runtimeID)
	issueID := f.Issue(t, "Receipt regression", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": agentID})
	taskID := f.Task(t, agentID, testutil.Cols{"workspace_id": f.WorkspaceID, "runtime_id": runtimeID, "issue_id": issueID, "originator_user_id": f.UserID, "initiator_user_id": f.UserID, "accountable_user_id": f.UserID, "status": "running", "dispatched_at": testutil.Raw("now()-interval '10 minutes'"), "started_at": testutil.Raw("now()-interval '10 minutes'")})
	task, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := h.Queries.GetAgentRuntime(context.Background(), task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := h.LDAP.Check(context.Background(), parseUUID(f.UserID))
	if err != nil {
		t.Fatal(err)
	}
	control, err := h.ldapControlToken(task, runtime, binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := executionlease.Renew(context.Background(), h.Queries, task, binding.Epoch); err != nil {
		t.Fatal(err)
	}
	f.Cleanup(t, "DELETE FROM seeyon_execution_lease WHERE workspace_id=$1", f.WorkspaceID)
	f.Cleanup(t, "DELETE FROM agent_task_queue WHERE workspace_id=$1", f.WorkspaceID)
	router := chi.NewRouter()
	router.Use(h.LDAPDaemonAuth(middleware.DaemonAuth(h.Queries, nil, nil)))
	router.Post("/api/daemon/tasks/{taskId}/complete", h.CompleteTask)
	router.Post("/api/daemon/tasks/{taskId}/cancel-ack", h.AckTaskCancelled)
	router.Post("/api/daemon/tasks/{taskId}/process-cleanup-confirmed", h.ConfirmTaskProcessCleanup)
	router.Post("/api/daemon/tasks/{taskId}/messages", h.ReportTaskMessages)
	return executionReceiptFixture{h: h, f: f, router: router, task: task, user: user, control: control, epoch: uuidToString(binding.Epoch)}
}

func (f executionReceiptFixture) request(path string, body any) *http.Request {
	return testutil.WithHeaders(ldapRequest("POST", "/api/daemon/tasks/"+uuidToString(f.task.ID)+"/"+path, f.user.Token, body),
		executionlease.ReceiptRuntimeHeader, uuidToString(f.task.RuntimeID), executionlease.ReceiptDispatchHeader, f.task.DispatchedAt.Time.UTC().Format(time.RFC3339Nano), executionlease.ReceiptEpochHeader, f.epoch)
}

func (f executionReceiptFixture) expire(t *testing.T) {
	t.Helper()
	f.f.Exec(t, "UPDATE seeyon_execution_lease SET expires_at=now()-interval '5 minutes',first_expired_at=now()-interval '4 minutes' WHERE task_id=$1", f.task.ID)
	if err := f.h.TaskService.ExpireLDAPExecutionLease(context.Background(), executionlease.Candidate{Task: f.task, Epoch: parseUUID(f.epoch)}); err != nil {
		t.Fatal(err)
	}
}

func TestLDAPExecutionReceiptReplaysOriginalCompletedRun(t *testing.T) {
	f := executionReceiptTest(t)
	f.expire(t)
	for i := 0; i < 2; i++ {
		testutil.Call(t, f.router.ServeHTTP, f.request("complete", map[string]any{"output": "Original successful result", "session_id": "receipt-session"})).Want(200)
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed' AND session_id='receipt-session'", f.task.ID); n != 1 {
		t.Fatal("original completion was not restored")
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 0 {
		t.Fatal("completed work was executed twice")
	}
}

func TestLDAPExecutionReceiptRejectsMismatchedIdentity(t *testing.T) {
	for _, header := range []string{executionlease.ReceiptRuntimeHeader, executionlease.ReceiptDispatchHeader, executionlease.ReceiptEpochHeader} {
		t.Run(header, func(t *testing.T) {
			f := executionReceiptTest(t)
			req := f.request("complete", map[string]string{"output": "must be refused"})
			if header == executionlease.ReceiptDispatchHeader {
				req.Header.Set(header, time.Now().UTC().Format(time.RFC3339Nano))
			} else {
				req.Header.Set(header, uuid.NewString())
			}
			status := 401
			if header != executionlease.ReceiptEpochHeader {
				status = 409
			}
			testutil.Call(t, f.router.ServeHTTP, req).Want(status)
			if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='running'", f.task.ID); n != 1 {
				t.Fatal("rejected receipt changed task")
			}
		})
	}
}

func TestLDAPExecutionReceiptStopRetriesAndKeepsRevocationSafe(t *testing.T) {
	f := executionReceiptTest(t)
	f.expire(t)
	for i := 0; i < 2; i++ {
		testutil.Call(t, f.router.ServeHTTP, f.request("cancel-ack", map[string]string{"failure_reason": "ldap_execution_lease_lapsed"})).Want(200)
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='failed' AND ldap_stop_ack_at IS NOT NULL", f.task.ID); n != 1 {
		t.Fatal("stop proof not settled")
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 1 {
		t.Fatalf("retry count=%d", n)
	}
}

func TestLDAPExecutionReceiptMessagesRetainTimeAndDeduplicate(t *testing.T) {
	f := executionReceiptTest(t)
	event := f.task.DispatchedAt.Time.Add(time.Second)
	body := map[string]any{"messages": []map[string]any{{"seq": 1, "type": "text", "content": "offline event", "created_at": event}}}
	for i := 0; i < 2; i++ {
		testutil.Call(t, f.router.ServeHTTP, f.request("messages", body)).Want(200)
	}
	if n := f.f.Count(t, "SELECT count(*) FROM task_message WHERE task_id=$1", f.task.ID); n != 1 {
		t.Fatalf("duplicate event count=%d", n)
	}
	var got time.Time
	f.f.QueryRow(t, "SELECT created_at FROM task_message WHERE task_id=$1", f.task.ID).Scan(&got)
	if !got.Equal(event) {
		t.Fatalf("event timestamp=%v want=%v", got, event)
	}
}

func TestLDAPExecutionReceiptCannotOverwriteExplicitCancellation(t *testing.T) {
	f := executionReceiptTest(t)
	if _, err := f.h.TaskService.CancelTaskByUser(context.Background(), f.task.ID, service.TaskCancellationActor{Type: "member", ID: parseUUID(f.user.User.ID), Name: f.user.User.Name}); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, f.router.ServeHTTP, f.request("cancel-ack", map[string]string{"failure_reason": "ldap_execution_lease_lapsed"})).Want(200)
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 0 {
		t.Fatal("user cancellation was retried")
	}
}

func (f executionReceiptFixture) sharedPublisher(t *testing.T) LoginResponse {
	t.Helper()
	// A separate publisher owns the execution machine, not the receiving Issue.
	directory := f.h.LDAP.Directory.(*ldapTestDirectory)
	publisher := ldapEmployee(t, f.h, directory, f.f, "publisher-"+uuid.NewString())
	publisherWS := f.f.Workspace(t, "Publisher workspace", uuid.NewString())
	f.f.Member(t, publisherWS, publisher.User.ID, "owner")
	f.f.Exec(t, "UPDATE agent_runtime SET workspace_id=$2,owner_id=$3 WHERE id=$1", f.task.RuntimeID, publisherWS, publisher.User.ID)
	f.f.Exec(t, "UPDATE agent SET workspace_id=$2,owner_id=$3 WHERE id=$1", f.task.AgentID, publisherWS, publisher.User.ID)
	f.f.InsertNoID(t, "agent_workspace_share", testutil.Cols{"agent_id": uuidToString(f.task.AgentID), "workspace_id": f.f.WorkspaceID, "created_by": publisher.User.ID}, "agent_id=$1 AND workspace_id=$2", f.task.AgentID, f.f.WorkspaceID)
	if n := f.f.Count(t, "SELECT count(*) FROM member WHERE workspace_id=$1 AND user_id=$2", f.f.WorkspaceID, publisher.User.ID); n != 0 {
		t.Fatal("publisher accidentally has receiver membership")
	}
	return publisher
}

func TestLDAPExecutionReceiptSharedProcessCleanup(t *testing.T) {
	f := executionReceiptTest(t)
	publisher := f.sharedPublisher(t)
	f.f.Exec(t, "UPDATE agent_task_queue SET status='failed',failure_reason='cleanup_unconfirmed',completed_at=now(),result=$2 WHERE id=$1", f.task.ID, piCleanupResult)
	// An ended run still needs to release its process fence after its user leaves.
	f.f.Exec(t, "UPDATE ldap_user_binding SET state='disabled',epoch=$2 WHERE user_id=$1", f.user.User.ID, uuid.NewString())
	request := func(token string) *http.Request {
		req := f.request("process-cleanup-confirmed", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		return req
	}
	testutil.Call(t, f.router.ServeHTTP, request(f.control)).Want(http.StatusUnauthorized)
	mismatched := request(publisher.Token)
	mismatched.Header.Set(executionlease.ReceiptEpochHeader, uuid.NewString())
	testutil.Call(t, f.router.ServeHTTP, mismatched).Want(http.StatusUnauthorized)
	stale := request(publisher.Token)
	stale.Header.Set(executionlease.ReceiptDispatchHeader, time.Now().UTC().Format(time.RFC3339Nano))
	testutil.Call(t, f.router.ServeHTTP, stale).Want(http.StatusConflict)
	for _, want := range []bool{true, false} {
		var out struct {
			Confirmed bool `json:"confirmed"`
		}
		testutil.Call(t, f.router.ServeHTTP, request(publisher.Token)).Want(http.StatusOK).JSON(&out)
		if out.Confirmed != want {
			t.Fatalf("confirmed=%t, want %t", out.Confirmed, want)
		}
	}
	if f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='failed' AND failure_reason='cleanup_unconfirmed' AND result->>'process_cleanup_confirmed'='true'", f.task.ID) != 1 {
		t.Fatal("cleanup must release only the process fence")
	}
}

func TestLDAPExecutionReceiptSharedPublisherNeedsNoReceiverMembership(t *testing.T) {
	f := executionReceiptTest(t)
	publisher := f.sharedPublisher(t)
	f.expire(t)
	req := f.request("complete", map[string]string{"output": "Shared original result"})
	req.Header.Set("Authorization", "Bearer "+publisher.Token)
	testutil.Call(t, f.router.ServeHTTP, req).Want(200)
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed'", f.task.ID); n != 1 {
		t.Fatal("publisher result not delivered")
	}
}

func TestLDAPExecutionReceiptBeforeRenewalAcceptsSignedStopAfterRevocation(t *testing.T) {
	f := executionReceiptTest(t)
	f.f.Exec(t, "DELETE FROM seeyon_execution_lease WHERE task_id=$1", f.task.ID)
	f.f.Exec(t, "UPDATE ldap_user_binding SET state='disabled',epoch=$2 WHERE user_id=$1", f.user.User.ID, uuid.NewString())
	req := f.request("cancel-ack", map[string]string{"failure_reason": "ldap_authorization_revoked"})
	req.Header.Set("Authorization", "Bearer "+f.control)
	testutil.Call(t, f.router.ServeHTTP, req).Want(200)
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='cancelled' AND ldap_stop_ack_at IS NOT NULL", f.task.ID); n != 1 {
		t.Fatal("signed stop before the first renewal was not acknowledged")
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 0 {
		t.Fatal("revoked execution was retried")
	}
}
