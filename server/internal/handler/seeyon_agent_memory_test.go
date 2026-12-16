package handler

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestSeeyonMemoryOldRuntimeCannotRunManagedMemory(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	for _, tc := range []struct{ name, metadata, header string }{
		{"old", `{}`, ""}, {"previous-v1", `{"capabilities":["seeyon-agent-memory-v1"]}`, "seeyon-agent-memory-v1"}, {"stale-registration", `{"capabilities":["seeyon-agent-memory-v2"]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			id, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
			h := *testHandler
			h.ConfigureSeeyonAgents(testPool)
			a, err := h.Queries.GetAgent(ctx, parseUUID(id))
			if err != nil {
				t.Fatal(err)
			}
			task := db.AgentTaskQueue{AgentID: a.ID, OriginatorUserID: a.OwnerID, WorkspaceID: a.WorkspaceID, RuntimeID: a.RuntimeID}
			r := httptest.NewRequest("POST", "/", nil)
			r.Header.Set("X-Client-Capabilities", tc.header)
			resp := AgentTaskResponse{WorkspaceID: testWorkspaceID, Agent: &TaskAgentData{Instructions: "original guidance"}}
			rt, err := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
			if err != nil {
				t.Fatal(err)
			}
			rt.Metadata = []byte(tc.metadata)
			if err = h.applySeeyonMemory(ctx, r, &task, rt, a, &resp); err != nil {
				t.Fatalf("ordinary Agent affected: %v", err)
			}
			seedClaimMemory(t, &h, id)
			err = h.applySeeyonMemory(ctx, r, &task, rt, a, &resp)
			var api *plaza.APIError
			if !errors.As(err, &api) || api.Code != "memory_runtime_upgrade_required" {
				t.Fatalf("old runtime executed stale memory: %v", err)
			}
			task.OriginatorUserID = parseUUID(plaza.NewID())
			if err = h.applySeeyonMemory(ctx, r, &task, rt, a, &resp); err != nil || resp.SeeyonMemory != nil {
				t.Fatalf("fresh colleague task affected by owner's private memory: %v", err)
			}
			task.OriginatorUserID = a.OwnerID
			dbfx.Exec(t, `UPDATE seeyon_agent_memory SET data=jsonb_set(data,'{status}','"disabled"') WHERE scope_id=$1`, id)
			if err = h.applySeeyonMemory(ctx, r, &task, rt, a, &resp); err != nil || resp.SeeyonMemory != nil {
				t.Fatalf("fresh task blocked after disabling last memory: %v", err)
			}

		})
	}
}

func TestSeeyonMemoryLargeBatchReservesTransportHeadroom(t *testing.T) {
	used := 0
	resp := AgentTaskResponse{SeeyonMemory: &agentmemory.Bundle{Entries: []agentmemory.Entry{{Content: strings.Repeat("m", 7*1024*1024)}}}}
	for i := 0; i < 3; i++ {
		if !reserveSeeyonMemoryClaim(resp, &used) {
			t.Fatal("bounded memory task unexpectedly omitted")
		}
	}
	previous := used
	if reserveSeeyonMemoryClaim(resp, &used) || used != previous {
		t.Fatal("large batch can overflow websocket frame")
	}
	if !reserveSeeyonMemoryClaim(AgentTaskResponse{}, &used) {
		t.Fatal("ordinary no-memory task affected by memory budget")
	}
}

func seedClaimMemory(t *testing.T, h *Handler, agentID string) {
	t.Helper()
	body := `{"agent_id":"` + agentID + `","kind":"experience","title":"缓存排查","content":"Check the cache isolation boundary.","tags":["缓存"],"load_mode":"matched","status":"active"}`
	r := httptest.NewRequest(http.MethodPost, "/memory", strings.NewReader(body))
	r.Header.Set("X-User-ID", testUserID)
	r.Header.Set("X-Workspace-ID", testWorkspaceID)
	testutil.Call(t, h.SeeyonAgents.Router().ServeHTTP, r).Want(201)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE scope_id=$1`, agentID)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE agent_id=$1`, agentID)
}

func TestSeeyonMemoryClaimUsesActualChatAndAssignedIssueText(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	for _, chat := range []bool{true, false} {
		t.Run(map[bool]string{true: "chat", false: "assigned-issue"}[chat], func(t *testing.T) {
			ctx := context.Background()
			agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
			h := *testHandler
			h.ConfigureSeeyonAgents(testPool)
			seedClaimMemory(t, &h, agentID)
			runtime, err := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
			if err != nil {
				t.Fatal(err)
			}
			runtime.Metadata = []byte(`{"capabilities":["seeyon-agent-memory-v2"]}`)
			cols := testutil.Cols{"runtime_id": runtimeID, "originator_user_id": testUserID, "accountable_user_id": testUserID, "status": "dispatched", "dispatched_at": time.Now()}
			if chat {
				session := dbfx.ChatSession(t, agentID)
				dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "role": "user", "content": "请检查缓存失效问题"})
				cols["chat_session_id"] = session
			} else {
				issue := dbfx.Issue(t, "Assigned issue", testutil.Cols{"description": "排查缓存边界问题"})
				cols["issue_id"] = issue
			}
			taskID := dbfx.Task(t, agentID, cols)
			task, err := h.Queries.GetAgentTask(ctx, parseUUID(taskID))
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "/", nil)
			r.Header.Set("X-User-ID", testUserID)
			r.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2")
			resp, _, _, _, _, failure := h.buildClaimedTaskResponse(r, &task, runtime, runtimeID, testWorkspaceID)
			if failure != nil {
				t.Fatalf("claim failed: %+v", failure)
			}
			if resp.SeeyonMemory == nil || len(resp.SeeyonMemory.Entries) != 1 || !resp.SeeyonMemory.Entries[0].Selected {
				raw, _ := json.Marshal(resp.SeeyonMemory)
				t.Fatalf("actual input did not match rule: %s", raw)
			}
		})
	}
}

func TestSeeyonMemoryTransientClaimFailureRequeuesExactTask(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	id := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "status": "dispatched", "dispatched_at": time.Now(), "originator_user_id": testUserID, "accountable_user_id": testUserID})
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	failure := testHandler.rejectSeeyonMemoryClaim(ctx, &task, errors.New("transient database connection reset"))
	current, err := testHandler.Queries.GetAgentTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failure.settled || failure.status != 503 || current.Status != "queued" || current.FailureReason.Valid {
		t.Fatalf("transient outage made task permanent: %+v %s", failure, current.Status)
	}
}

type failMemoryReadTracer struct{}

func (failMemoryReadTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "seeyon_agent_memory_delivery") {
		failed, cancel := context.WithCancel(ctx)
		cancel()
		return failed
	}
	return ctx
}
func (failMemoryReadTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestSeeyonMemoryClaimHookRecoversFromTransientDatabaseFailure(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	config := testPool.Config()
	config.ConnConfig.Tracer = failMemoryReadTracer{}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	h.SeeyonAgentStore = &plaza.Store{Pool: pool}
	issue := dbfx.Issue(t, "Memory transient failure")
	id := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issue, "status": "dispatched", "dispatched_at": time.Now(), "originator_user_id": testUserID, "accountable_user_id": testUserID})
	task, _ := h.Queries.GetAgentTask(ctx, parseUUID(id))
	runtime, _ := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
	runtime.Metadata = []byte(`{"capabilities":["seeyon-agent-memory-v2"]}`)
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-User-ID", testUserID)
	r.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2")
	_, _, _, _, _, failure := h.buildClaimedTaskResponse(r, &task, runtime, runtimeID, testWorkspaceID)
	current, _ := h.Queries.GetAgentTask(ctx, task.ID)
	if failure == nil || failure.outcome != "error_agent_memory_load" || current.Status != "queued" || current.FailureReason.Valid {
		t.Fatalf("claim hook did not preserve transient task: %+v, %s", failure, current.Status)
	}
}

func TestSeeyonMemoryStripsOnlyGeneratedGuidanceAndProtectsPrivateResume(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	seedClaimMemory(t, &h, agentID)
	a, _ := h.Queries.GetAgent(ctx, parseUUID(agentID))
	runtime, _ := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
	runtime.Metadata = []byte(`{"capabilities":["seeyon-agent-memory-v2"]}`)
	id := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "originator_user_id": testUserID, "accountable_user_id": testUserID})
	task, _ := h.Queries.GetAgentTask(ctx, parseUUID(id))
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2")
	resp := AgentTaskResponse{WorkspaceID: testWorkspaceID, Agent: &TaskAgentData{Instructions: "Custom guidance\n\nFor this agent's reusable working guidance, read `old/rules.md` from the bound workspace. Apply only relevant guidance and verify it against the current task; preserve the workspace's shared rules."}}
	if err := h.applySeeyonMemory(ctx, r, &task, runtime, a, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Agent.Instructions != "Custom guidance" {
		t.Fatal("generated legacy guidance was not replaced precisely")
	}
	// Even an older client must not resume another invoker's native private history.
	task.OriginatorUserID = parseUUID(plaza.NewID())
	resp = AgentTaskResponse{WorkspaceID: testWorkspaceID, Agent: &TaskAgentData{}, PriorSessionID: "owner-private-session"}
	r.Header.Del("X-Client-Capabilities")
	if err := h.applySeeyonMemory(ctx, r, &task, runtime, a, &resp); err != nil || resp.SeeyonMemory != nil {
		t.Fatalf("isolated colleague task should start without owner memory: %v", err)
	}
	if resp.PriorSessionID != "" || !resp.PriorSessionResumeUnavailable {
		t.Fatal("private native history was reused for another invoker")
	}
}

func TestSeeyonMemorySharedAgentPreservesNonOwnerSessionAndIsolatesOwnerPrivateSession(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	// Seed owner-private memory on the agent.
	seedClaimMemory(t, &h, agentID)

	a, err := h.Queries.GetAgent(ctx, parseUUID(agentID))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	runtime.Metadata = []byte(`{"capabilities":["seeyon-agent-memory-v2"]}`)
	colleagueID := dbfx.User(t, "Colleague", "colleague-"+plaza.NewID()+"@example.test")

	// 1. Owner runs turn 1 with private memory -> records a private delivery under session "owner-priv-sess".
	ownerTask1ID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
		"status":              "completed",
		"session_id":          "owner-priv-sess",
	})
	ownerTask1, _ := h.Queries.GetAgentTask(ctx, parseUUID(ownerTask1ID))
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2")
	ownerResp1 := AgentTaskResponse{WorkspaceID: testWorkspaceID, Agent: &TaskAgentData{Instructions: "base"}}
	if err := h.applySeeyonMemory(ctx, r, &ownerTask1, runtime, a, &ownerResp1); err != nil {
		t.Fatalf("owner turn 1 failed: %v", err)
	}
	if ownerResp1.SeeyonMemory == nil || len(ownerResp1.SeeyonMemory.Entries) != 1 || ownerResp1.SeeyonMemory.Entries[0].Scope != "agent" {
		t.Fatalf("owner turn 1 expected private memory entry, got %+v", ownerResp1.SeeyonMemory)
	}

	// 2. Colleague runs turn 1 on a fresh session -> receives empty/public-only bundle, records session "colleague-sess".
	colleagueTask1ID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"originator_user_id":  colleagueID,
		"accountable_user_id": colleagueID,
		"status":              "completed",
		"session_id":          "colleague-sess",
	})
	colleagueTask1, _ := h.Queries.GetAgentTask(ctx, parseUUID(colleagueTask1ID))
	colleagueResp1 := AgentTaskResponse{WorkspaceID: testWorkspaceID, Agent: &TaskAgentData{Instructions: "base"}}
	if err := h.applySeeyonMemory(ctx, r, &colleagueTask1, runtime, a, &colleagueResp1); err != nil {
		t.Fatalf("colleague turn 1 failed: %v", err)
	}
	if colleagueResp1.SeeyonMemory == nil || len(colleagueResp1.SeeyonMemory.Entries) != 0 {
		t.Fatalf("colleague must not receive owner-private memory, got %+v", colleagueResp1.SeeyonMemory)
	}

	// 3. Colleague runs turn 2 resuming "colleague-sess" -> MUST preserve PriorSessionID and attach SeeyonMemoryPrior!
	colleagueTask2ID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"originator_user_id":  colleagueID,
		"accountable_user_id": colleagueID,
		"status":              "dispatched",
	})
	colleagueTask2, _ := h.Queries.GetAgentTask(ctx, parseUUID(colleagueTask2ID))
	colleagueResp2 := AgentTaskResponse{
		WorkspaceID:    testWorkspaceID,
		PriorSessionID: "colleague-sess",
		Agent:          &TaskAgentData{Instructions: "base"},
	}
	if err := h.applySeeyonMemory(ctx, r, &colleagueTask2, runtime, a, &colleagueResp2); err != nil {
		t.Fatalf("colleague turn 2 failed: %v", err)
	}
	if colleagueResp2.PriorSessionID != "colleague-sess" || colleagueResp2.PriorSessionResumeUnavailable {
		t.Fatalf("non-owner clean session was wrongly wiped: prior=%q unavailable=%v", colleagueResp2.PriorSessionID, colleagueResp2.PriorSessionResumeUnavailable)
	}
	if colleagueResp2.SeeyonMemoryPrior == nil || colleagueResp2.SeeyonMemoryPrior.ContentChecksum == "" {
		t.Fatalf("resumed claim missing SeeyonMemoryPrior: %+v", colleagueResp2.SeeyonMemoryPrior)
	}

	// 4. Colleague attempts to resume "owner-priv-sess" (which received owner-private memory) -> MUST still be wiped (fail-closed privacy)!
	colleagueTask3ID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"originator_user_id":  colleagueID,
		"accountable_user_id": colleagueID,
		"status":              "dispatched",
	})
	colleagueTask3, _ := h.Queries.GetAgentTask(ctx, parseUUID(colleagueTask3ID))
	colleagueResp3 := AgentTaskResponse{
		WorkspaceID:    testWorkspaceID,
		PriorSessionID: "owner-priv-sess",
		Agent:          &TaskAgentData{Instructions: "base"},
	}
	if err := h.applySeeyonMemory(ctx, r, &colleagueTask3, runtime, a, &colleagueResp3); err != nil {
		t.Fatalf("colleague turn 3 failed: %v", err)
	}
	if colleagueResp3.PriorSessionID != "" || !colleagueResp3.PriorSessionResumeUnavailable {
		t.Fatalf("owner private session was NOT isolated from non-owner: prior=%q unavailable=%v", colleagueResp3.PriorSessionID, colleagueResp3.PriorSessionResumeUnavailable)
	}
	if colleagueResp3.SeeyonMemoryPrior != nil {
		t.Fatalf("wiped session must not carry SeeyonMemoryPrior: %+v", colleagueResp3.SeeyonMemoryPrior)
	}

	// 5. Owner runs turn 2 resuming "owner-priv-sess" -> preserves session AND attaches SeeyonMemoryPrior.
	ownerTask2ID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
		"status":              "dispatched",
	})
	ownerTask2, _ := h.Queries.GetAgentTask(ctx, parseUUID(ownerTask2ID))
	ownerResp2 := AgentTaskResponse{
		WorkspaceID:    testWorkspaceID,
		PriorSessionID: "owner-priv-sess",
		Agent:          &TaskAgentData{Instructions: "base"},
	}
	if err := h.applySeeyonMemory(ctx, r, &ownerTask2, runtime, a, &ownerResp2); err != nil {
		t.Fatalf("owner turn 2 failed: %v", err)
	}
	if ownerResp2.PriorSessionID != "owner-priv-sess" || ownerResp2.PriorSessionResumeUnavailable {
		t.Fatalf("owner session unexpectedly dropped: prior=%q unavailable=%v", ownerResp2.PriorSessionID, ownerResp2.PriorSessionResumeUnavailable)
	}
	if ownerResp2.SeeyonMemoryPrior == nil || ownerResp2.SeeyonMemoryPrior.ContentChecksum != ownerResp1.SeeyonMemory.ContentChecksum {
		t.Fatalf("owner turn 2 prior checksum mismatch: got=%+v want=%q", ownerResp2.SeeyonMemoryPrior, ownerResp1.SeeyonMemory.ContentChecksum)
	}

	// 6. Missing delivery evidence on a resumable session (e.g. legacy task without delivery row
	//    or pre-upgrade pruned delivery) MUST fail closed when private memory exists on the agent.
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"originator_user_id":  colleagueID,
		"accountable_user_id": colleagueID,
		"status":              "completed",
		"session_id":          "missing-evidence-sess",
	})
	missingTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"originator_user_id":  colleagueID,
		"accountable_user_id": colleagueID,
		"status":              "dispatched",
	})
	missingTask, _ := h.Queries.GetAgentTask(ctx, parseUUID(missingTaskID))
	missingResp := AgentTaskResponse{
		WorkspaceID:    testWorkspaceID,
		PriorSessionID: "missing-evidence-sess",
		Agent:          &TaskAgentData{Instructions: "base"},
	}
	if err := h.applySeeyonMemory(ctx, r, &missingTask, runtime, a, &missingResp); err != nil {
		t.Fatalf("missing-evidence claim failed: %v", err)
	}
	if missingResp.PriorSessionID != "" || !missingResp.PriorSessionResumeUnavailable {
		t.Fatalf("session lacking delivery evidence was not fail-closed: prior=%q unavailable=%v", missingResp.PriorSessionID, missingResp.PriorSessionResumeUnavailable)
	}
}

func TestSeeyonMemoryIndexRequiresBothRuntimeAndClaimSupport(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	seedClaimMemory(t, &h, agentID)
	agent, err := h.Queries.GetAgent(ctx, parseUUID(agentID))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	capabilities := []string{"seeyon-agent-memory-v2", agentmemory.IndexedExperiencesCapability}
	for _, tc := range []struct {
		name                         string
		registered, claimed, indexed bool
	}{
		{"older-runtime", false, true, false},
		{"older-claim", true, false, false},
		{"indexed", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issue := dbfx.Issue(t, "缓存排查")
			id := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issue, "runtime_id": runtimeID, "originator_user_id": testUserID, "accountable_user_id": testUserID})
			task, err := h.Queries.GetAgentTask(ctx, parseUUID(id))
			if err != nil {
				t.Fatal(err)
			}
			registered, claimed := capabilities[:1], capabilities[:1]
			if tc.registered {
				registered = capabilities
			}
			if tc.claimed {
				claimed = capabilities
			}
			runtime.Metadata, _ = json.Marshal(map[string]any{"capabilities": registered})
			req := httptest.NewRequest("POST", "/", nil)
			req.Header.Set("X-Client-Capabilities", strings.Join(claimed, ","))
			resp := AgentTaskResponse{Agent: &TaskAgentData{}, WorkspaceID: testWorkspaceID, ChatMessage: "请排查缓存"}
			if err := h.applySeeyonMemory(ctx, req, &task, runtime, agent, &resp); err != nil {
				t.Fatal(err)
			}
			b := resp.SeeyonMemory
			if b == nil || b.IndexedExperiences != tc.indexed || len(b.Entries) != 1 || b.Entries[0].Selected == tc.indexed {
				t.Fatalf("wrong task projection: %#v", b)
			}
			if !tc.indexed {
				return
			}
			req.Header.Set("X-Client-Capabilities", capabilities[0])
			err = h.applySeeyonMemory(ctx, req, &task, runtime, agent, &resp)
			var api *plaza.APIError
			if !errors.As(err, &api) || api.Code != "memory_runtime_upgrade_required" {
				t.Fatalf("older client received a frozen large snapshot: %v", err)
			}
		})
	}
}

func TestSeeyonMemoryDocDiscussionScope(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	for _, indexed := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "indexed"}[indexed], func(t *testing.T) {
			ctx := t.Context()
			id, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
			h := *testHandler
			h.ConfigureSeeyonAgents(testPool)
			dbfx.Cleanup(t, "DELETE FROM seeyon_agent_memory WHERE scope_id=$1", id)
			dbfx.Cleanup(t, "DELETE FROM seeyon_agent_memory_delivery WHERE agent_id=$1", id)
			doc := createDocForTest(t)
			dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE doc_id=$1", doc.ID)
			dbfx.Cleanup(t, "DELETE FROM doc_comment WHERE doc_id=$1", doc.ID)
			for _, rule := range []struct{ title, tag, mode, scope string }{
				{"Only issues", "unrelated", "always", "issue"},
				{"Only chat", "unrelated", "always", "chat"},
				{"Check scope", "部门范围", "matched", ""},
				{"Check quote", "Original", "matched", ""},
			} {
				raw, _ := json.Marshal(map[string]any{"agent_id": id, "kind": "rule", "title": rule.title, "tags": []string{rule.tag}, "content": rule.title + " guidance.", "load_mode": rule.mode, "task_type": rule.scope, "status": "active"})
				r := httptest.NewRequest("POST", "/memory", strings.NewReader(string(raw)))
				r.Header.Set("X-User-ID", testUserID)
				r.Header.Set("X-Workspace-ID", testWorkspaceID)
				testutil.Call(t, h.SeeyonAgents.Router().ServeHTTP, r).Want(201)
			}
			testutil.Call(t, h.CreateDocComment, withURLParam(newRequest("POST", "/comments", map[string]any{"content": "请核对部门范围 [@A](mention://agent/" + id + ")", "anchor_quote": "Original"}), "id", doc.ID)).Want(201)
			tasks := docTasksFor(t, doc.ID)
			if len(tasks) != 1 {
				t.Fatalf("doc tasks=%d", len(tasks))
			}
			task, err := h.Queries.GetAgentTask(ctx, parseUUID(tasks[0].ID))
			if err != nil {
				t.Fatal(err)
			}
			runtime, err := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
			if err != nil {
				t.Fatal(err)
			}
			caps := []string{"seeyon-agent-memory-v2", protocol.DaemonCapabilityDocCommentV1}
			if indexed {
				caps = append(caps, agentmemory.IndexedExperiencesCapability)
			}
			runtime.Metadata, _ = json.Marshal(map[string]any{"capabilities": caps})
			req := newRequest("POST", "/claim", nil)
			req.Header.Set("X-Client-Capabilities", strings.Join(caps, ","))
			resp, _, _, _, _, failure := h.buildClaimedTaskResponse(req, &task, runtime, runtimeID, testWorkspaceID)
			if failure != nil {
				t.Fatalf("claim: %+v", failure)
			}
			if resp.SeeyonMemory == nil {
				t.Fatal("missing doc memory")
			}
			entries := resp.SeeyonMemory.Entries
			if len(entries) != 2 || !entries[0].Selected || !entries[1].Selected || strings.Contains(entries[0].Title+entries[1].Title, "Only") {
				t.Fatalf("unexpected doc projection: %+v", entries)
			}
		})
	}
}
