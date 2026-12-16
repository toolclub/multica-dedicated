package handler

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestProjectScopedMemoryStartsFreshNativeContextAfterMove(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	agent, rt, _ := createRuntimeGuardAgent(t, ctx)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	p1, p2 := dbfx.Project(t, "Original policy"), dbfx.Project(t, "New policy")
	create := httptest.NewRequest("POST", "/memory", strings.NewReader(`{"agent_id":"`+agent+`","project_id":"`+p1+`","kind":"experience","title":"Policy","content":"Only for the source project."}`))
	create.Header.Set("X-User-ID", testUserID)
	create.Header.Set("X-Workspace-ID", testWorkspaceID)
	testutil.Call(t, h.SeeyonAgents.Router().ServeHTTP, create).Want(201)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE scope_id=$1`, agent)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE agent_id=$1`, agent)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_memory_event WHERE scope_id=$1`, agent)
	chat := dbfx.ChatSession(t, agent, testutil.Cols{"project_id": p1})
	newTask := func(extras testutil.Cols) db.AgentTaskQueue {
		t.Helper()
		cols := testutil.Cols{"runtime_id": rt, "originator_user_id": testUserID, "accountable_user_id": testUserID, "chat_session_id": chat}
		for k, v := range extras {
			cols[k] = v
		}
		task, e := h.Queries.GetAgentTask(ctx, parseUUID(dbfx.Task(t, agent, cols)))
		if e != nil {
			t.Fatal(e)
		}
		return task
	}
	prev := newTask(testutil.Cols{"status": "completed", "session_id": "scope-" + chat, "work_dir": "/work/" + chat})
	next := newTask(nil)
	a, e := h.Queries.GetAgent(ctx, parseUUID(agent))
	if e != nil {
		t.Fatal(e)
	}
	runtime, e := h.Queries.GetAgentRuntime(ctx, parseUUID(rt))
	if e != nil {
		t.Fatal(e)
	}
	runtime.Metadata = []byte(`{"capabilities":["seeyon-agent-memory-v2"]}`)
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2")
	resp := AgentTaskResponse{Agent: &TaskAgentData{}, WorkspaceID: testWorkspaceID, ProjectID: p1}
	if e = h.applySeeyonMemory(ctx, r, &prev, runtime, a, &resp); e != nil || !resp.SeeyonMemory.HasPrivateEntries() {
		t.Fatalf("first project claim: %v", e)
	}
	dbfx.Exec(t, `UPDATE chat_session SET project_id=$2 WHERE id=$1`, chat, p2)
	for _, header := range []string{"", "seeyon-agent-memory-v2"} {
		r.Header.Set("X-Client-Capabilities", header)
		resp = AgentTaskResponse{Agent: &TaskAgentData{}, WorkspaceID: testWorkspaceID, ProjectID: p2, PriorWorkDir: prev.WorkDir.String, PriorSessionID: prev.SessionID.String}
		if e = h.applySeeyonMemory(ctx, r, &next, runtime, a, &resp); e != nil {
			t.Fatalf("fresh new-project claim: %v", e)
		}
		if resp.PriorWorkDir != "" || resp.PriorSessionID != "" || !resp.PriorSessionResumeUnavailable || resp.SeeyonMemory.HasPrivateEntries() {
			t.Fatalf("cross-project continuation reused with %q", header)
		}
	}
}
