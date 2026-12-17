package handler

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/seeyon/executionlease"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestReportTaskMessagesSharedDaemonKeepsReceiverScope(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	publisher := dbfx.Workspace(t, "Transcript publisher", uuid.NewString())
	dbfx.Member(t, publisher, testUserID, "owner")
	daemon := "shared-reporter-" + uuid.NewString()
	runtime := dbfx.Runtime(t, "Shared reporter", testutil.Cols{"workspace_id": publisher, "daemon_id": daemon})
	agent := dbfx.Agent(t, "Shared executor", runtime, testutil.Cols{"workspace_id": publisher})
	dbfx.InsertNoID(t, "agent_workspace_share", testutil.Cols{"agent_id": agent, "workspace_id": testWorkspaceID, "created_by": testUserID}, "agent_id=$1", agent)
	issue := dbfx.Issue(t, "Receiver's task")
	task := dbfx.Task(t, agent, testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": issue, "runtime_id": runtime, "status": "running"})
	spy := &queryNameSpy{DBTX: testPool}
	h := handlerOn(spy)
	h.Bus = events.New()
	var published []events.Event
	h.Bus.Subscribe(protocol.EventTaskMessage, func(e events.Event) { published = append(published, e) })
	report := func(workspace, name string) *testutil.Response {
		t.Helper()
		body := map[string]any{"messages": []any{map[string]any{"seq": 1, "type": "text", "content": "shared progress"}}}
		r := newDaemonTokenRequest("POST", "/api/daemon/tasks/"+task+"/messages", body, workspace, name)
		return testutil.Call(t, h.ReportTaskMessages, testutil.WithURLParams(r, "taskId", task))
	}
	report(testWorkspaceID, daemon).Want(http.StatusNotFound)
	report(publisher, "wrong-daemon").Want(http.StatusNotFound)
	spy.take()
	report(publisher, daemon).Want(http.StatusOK)
	if names := spy.take(); !slices.Equal(names, []string{"GetTaskMessageReportTarget", "CreateTaskMessages"}) {
		t.Fatalf("unexpected queries for shared issuer: %v", names)
	}
	if len(published) != 1 || published[0].WorkspaceID != testWorkspaceID || published[0].TaskID != task {
		t.Fatal("shared publisher replaced the receiver's transcript audience")
	}
}

func TestLDAPExecutionReceiptSharedTranscriptPreservesDispatchAndAudience(t *testing.T) {
	f := executionReceiptTest(t)
	publisher := ldapEmployee(t, f.h, f.h.LDAP.Directory.(*ldapTestDirectory), f.f, "publisher-"+uuid.NewString())
	publisherWS := f.f.Workspace(t, "Publisher workspace", uuid.NewString())
	f.f.Member(t, publisherWS, publisher.User.ID, "owner")
	f.f.Exec(t, "UPDATE agent_runtime SET workspace_id=$2,owner_id=$3 WHERE id=$1", f.task.RuntimeID, publisherWS, publisher.User.ID)
	f.f.Exec(t, "UPDATE agent SET workspace_id=$2,owner_id=$3,tool_details_visibility='restricted' WHERE id=$1", f.task.AgentID, publisherWS, publisher.User.ID)
	f.f.InsertNoID(t, "agent_workspace_share", testutil.Cols{"agent_id": uuidToString(f.task.AgentID), "workspace_id": f.f.WorkspaceID, "created_by": publisher.User.ID}, "agent_id=$1 AND workspace_id=$2", f.task.AgentID, f.f.WorkspaceID)
	project := f.f.Project(t, "Receiver project")
	f.f.Exec(t, "UPDATE issue SET project_id=$2 WHERE id=$1", f.task.IssueID, project)
	rt, err := f.h.Queries.GetAgentRuntime(t.Context(), f.task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := f.h.LDAP.Check(t.Context(), f.task.OriginatorUserID)
	if err != nil {
		t.Fatal(err)
	}
	control, err := f.h.ldapControlToken(f.task, rt, binding)
	if err != nil {
		t.Fatal(err)
	}
	spy := &queryNameSpy{DBTX: testPool}
	f.h.Queries = db.New(spy)
	f.h.TaskTranscriptWatch = &memoryTaskTranscriptWatch{}
	var published []events.Event
	f.h.Bus.Subscribe(protocol.EventTaskMessage, func(e events.Event) { published = append(published, e) })
	path := "/api/daemon/tasks/" + uuidToString(f.task.ID) + "/messages"
	when := f.task.DispatchedAt.Time.Add(time.Second)
	msg := map[string]any{"seq": 1, "type": "tool_use", "tool": "Bash", "content": "step", "created_at": when}
	body := map[string]any{"messages": []any{msg}}
	// The live LDAP capability has no daemon-token owner. A replay through
	// the publisher's normal credential must reuse the original event ID.
	var ack TaskMessageBatchResponse
	testutil.Call(t, f.router.ServeHTTP, ldapRequest("POST", path, control, body)).Want(200).JSON(&ack)
	if ack.FlushIntervalMs <= 0 {
		t.Fatal("missing adaptive flush interval")
	}
	spy.take()
	msg["idempotency_key"] = "daemon-dispatch:" + f.task.DispatchedAt.Time.UTC().Format(time.RFC3339Nano) + ":1"
	replay := func() *http.Request {
		req := f.request("messages", body)
		req.Header.Set("Authorization", "Bearer "+publisher.Token)
		return req
	}
	testutil.Call(t, f.router.ServeHTTP, replay()).Want(200)
	if names := spy.take(); slices.Contains(names, "GetAgentRuntime") || slices.Contains(names, "GetAgentTask") || !slices.Contains(names, "GetTaskMessageReportTarget") {
		t.Fatalf("replay lost the narrow target read: %v", names)
	}
	if len(published) != 1 {
		t.Fatalf("published %d events, want 1", len(published))
	}
	event := published[0]
	if event.WorkspaceID != f.f.WorkspaceID || !event.IssueProjectKnown || event.IssueProjectID != project || !event.ToolDetailsRestricted || !event.ToolDetailReaders[publisher.User.ID] || event.ToolDetailReaders[f.user.User.ID] {
		t.Fatal("shared transcript lost its issue project or broadened its tool audience")
	}
	var created time.Time
	f.f.QueryRow(t, "SELECT created_at FROM task_message WHERE task_id=$1", f.task.ID).Scan(&created)
	if !created.Equal(when) {
		t.Fatal("replay lost the original dispatch time")
	}
	msg["seq"] = 2
	delete(msg, "idempotency_key")
	testutil.Call(t, f.router.ServeHTTP, f.request("messages", body)).Want(http.StatusNotFound)
	stale := replay()
	stale.Header.Set(executionlease.ReceiptDispatchHeader, when.UTC().Format(time.RFC3339Nano))
	testutil.Call(t, f.router.ServeHTTP, stale).Want(http.StatusConflict)
	f.f.Exec(t, "UPDATE ldap_user_binding SET epoch=$2 WHERE user_id=$1", f.user.User.ID, uuid.NewString())
	testutil.Call(t, f.router.ServeHTTP, replay()).Want(http.StatusUnauthorized)
	testutil.Call(t, f.router.ServeHTTP, ldapRequest("POST", path, control, body)).Want(http.StatusUnauthorized)
	if n := f.f.Count(t, "SELECT count(*) FROM task_message WHERE task_id=$1", f.task.ID); n != 1 || len(published) != 1 {
		t.Fatal("incorrect dispatch, runtime owner or revoked epoch persisted or broadcast a message")
	}
}
