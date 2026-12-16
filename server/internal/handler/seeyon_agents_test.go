package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestSeeyonPlazaUsesRealTaskQueueAndCancellation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	daemon := plaza.NewID()
	rt := dbfx.Runtime(t, "Plaza queue", testutil.Cols{"runtime_mode": "local", "provider": "codex", "daemon_id": daemon})
	source := dbfx.Agent(t, "Queue source", rt, testutil.Cols{"runtime_mode": "local", "instructions": "Follow the workspace rules."})
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	router := h.SeeyonAgents.Router()
	call := func(path string, body map[string]any) plaza.Operation {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw)))
		req.Header.Set("X-User-ID", testUserID)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != 200 && res.Code != 201 {
			t.Fatalf("%s returned %d: %s", path, res.Code, res.Body.String())
		}
		var op plaza.Operation
		if err := json.Unmarshal(res.Body.Bytes(), &op); err != nil {
			t.Fatal(err)
		}
		return op
	}
	op := call("/prepare", map[string]any{"workspace_id": testWorkspaceID, "runtime_id": rt, "source_agent_id": source, "local_root": "/workspace/test-plaza", "name": "Queue export", "request_key": plaza.NewID(), "personal_skills": true})
	clean := func(op plaza.Operation) {
		dbfx.Cleanup(t, `DELETE FROM agent WHERE id=$1`, op.Context.ExecutorID)
		dbfx.Cleanup(t, `DELETE FROM chat_session WHERE id=$1`, op.SessionID)
		dbfx.Cleanup(t, `DELETE FROM chat_message WHERE chat_session_id=$1`, op.SessionID)
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE chat_session_id=$1`, op.SessionID)
	}
	clean(op)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_operation WHERE id=$1`, op.ID)
	if op.TaskID == "" || op.Context.ExecutorID == source || op.SessionID == "" {
		t.Fatal("operation did not create a private task carrier")
	}
	agent, err := h.Queries.GetAgent(ctx, parseUUID(op.Context.ExecutorID))
	if err != nil {
		t.Fatal(err)
	}
	if agent.Kind != "system" || !strings.HasPrefix(agent.SystemKey.String, "agent_builder:seeyon:") {
		t.Fatal("wrong carrier lifecycle")
	}
	task, err := h.Queries.GetAgentTask(ctx, parseUUID(op.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	if uuidToString(task.RuntimeID) != rt || uuidToString(task.OriginatorUserID) != testUserID {
		t.Fatal("wrong runtime or attribution")
	}
	cancelled := call("/operations/"+op.ID+"/cancel", map[string]any{})
	if cancelled.State != "cancelled" {
		t.Fatal("cancel did not finish")
	}
	retry := call("/operations/"+op.ID+"/retry", map[string]any{})
	clean(retry)
	if retry.Attempt != op.Attempt+1 || retry.TaskID == op.TaskID || retry.SessionID == op.SessionID {
		t.Fatal("retry did not isolate generation")
	}
	_ = call("/operations/"+op.ID+"/cancel", map[string]any{})
}

func TestSeeyonWorkspaceDispatchOverridesOnlyMatchingDaemon(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	daemon := plaza.NewID()
	rt := dbfx.Runtime(t, "Seeyon binding", testutil.Cols{"runtime_mode": "local", "provider": "codex", "daemon_id": daemon})
	runtime, err := testHandler.Queries.GetAgentRuntime(ctx, parseUUID(rt))
	if err != nil {
		t.Fatal(err)
	}
	h := *testHandler
	h.SeeyonAgentStore = &plaza.Store{Pool: testPool}
	for _, root := range []string{"/workspace/alice-a", "/workspace/alice-b"} {
		aid := dbfx.Agent(t, "Expert "+root, rt, testutil.Cols{"runtime_mode": "local"})
		agent, err := h.Queries.GetAgent(ctx, parseUUID(aid))
		if err != nil {
			t.Fatal(err)
		}
		tid := dbfx.Task(t, aid, testutil.Cols{"runtime_id": rt})
		task, err := h.Queries.GetAgentTask(ctx, parseUUID(tid))
		if err != nil {
			t.Fatal(err)
		}
		dbfx.Exec(t, `INSERT INTO seeyon_agent_installation(agent_id,operation_id,owner_id,workspace_id,runtime_id,daemon_id,local_root,release_id,package_sha256) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, aid, plaza.NewID(), testUserID, testWorkspaceID, rt, daemon, root, plaza.NewID(), strings.Repeat("a", 64))
		dbfx.Cleanup(t, `DELETE FROM seeyon_agent_installation WHERE agent_id=$1`, aid)
		ref, _ := json.Marshal(map[string]string{"daemon_id": daemon, "local_path": "/old/project", "execution_mode": "worktree"})
		other, _ := json.Marshal(map[string]string{"daemon_id": "other-machine", "local_path": "/other/project"})
		resp := AgentTaskResponse{Agent: &TaskAgentData{ID: aid}, ProjectResources: []ProjectResourceData{{ID: "project", ResourceType: "local_directory", ResourceRef: ref}, {ID: "other", ResourceType: "local_directory", ResourceRef: other}, {ID: "docs", ResourceType: "url", ResourceRef: json.RawMessage(`{}`)}}}
		if err = h.applySeeyonWorkspace(ctx, &task, runtime, agent, &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.ProjectResources) != 3 || resp.ProjectResources[0].ID != "other" || !strings.Contains(resp.Agent.Instructions, root) {
			t.Fatal("binding overwrote unrelated resources or missed rules")
		}
		var got map[string]string
		_ = json.Unmarshal(resp.ProjectResources[2].ResourceRef, &got)
		if got["local_path"] != root || got["execution_mode"] != "in_place" {
			t.Fatal("agents on same daemon shared incorrect root")
		}
		resp.IsLeaderTask = true
		if err = h.applySeeyonWorkspace(ctx, &task, runtime, agent, &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.IsLeaderTask {
			t.Fatal("workspace binding must preserve leader coordination semantics")
		}
	}
}

func TestSeeyonAssemblyDoesNotPersistHelperPermissions(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	daemon := plaza.NewID()
	rt := dbfx.Runtime(t, "Seeyon assembly", testutil.Cols{"runtime_mode": "local", "provider": "codex", "daemon_id": daemon})
	aid := dbfx.Agent(t, "Assembly helper", rt, testutil.Cols{"runtime_mode": "local", "custom_args": testutil.Raw(`'["-c","sandbox_mode=\"read-only\""]'::jsonb`)})
	session := dbfx.ChatSession(t, aid)
	tid := dbfx.Task(t, aid, testutil.Cols{"runtime_id": rt, "chat_session_id": session, "originator_user_id": testUserID, "accountable_user_id": testUserID})
	op := plaza.Operation{ID: plaza.NewID(), OwnerID: testUserID, WorkspaceID: testWorkspaceID, Kind: "install", State: "pending", SessionID: session, TaskID: tid, Selection: plaza.Selection{WorkspaceID: testWorkspaceID, RuntimeID: rt, Root: "/not/created/yet", FullAccess: true, RequestKey: plaza.NewID()}, Context: plaza.Context{DaemonID: daemon, ExecutorID: aid}}
	h := *testHandler
	h.SeeyonAgentStore = &plaza.Store{Pool: testPool}
	if _, _, err := h.SeeyonAgentStore.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_operation WHERE id=$1`, op.ID)
	runtime, _ := h.Queries.GetAgentRuntime(ctx, parseUUID(rt))
	agent, _ := h.Queries.GetAgent(ctx, parseUUID(aid))
	task, _ := h.Queries.GetAgentTask(ctx, parseUUID(tid))
	ref, _ := json.Marshal(map[string]string{"daemon_id": daemon, "local_path": "/helper/workspace"})
	resp := AgentTaskResponse{Agent: &TaskAgentData{ID: aid, ConfinedWorkdir: "/helper/allowed"}, ProjectResources: []ProjectResourceData{{ResourceType: "local_directory", ResourceRef: ref}}}
	if err := h.applySeeyonWorkspace(ctx, &task, runtime, agent, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.ProjectResources) != 0 || !strings.Contains(strings.Join(resp.Agent.CustomArgs, " "), `danger-full-access`) {
		t.Fatal("assembly root or full access incorrect")
	}
	if resp.Agent.ConfinedWorkdir != "/helper/allowed" {
		t.Fatal("full-access assembly removed the configured filesystem jail")
	}
	saved, _ := h.Queries.GetAgent(ctx, parseUUID(aid))
	if strings.Contains(string(saved.CustomArgs), "danger-full-access") {
		t.Fatal("assembly changed personal helper permissions")
	}
}
