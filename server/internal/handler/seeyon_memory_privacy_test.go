package handler

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSeeyonMemoryPrivateRuntimeAndContinuationBoundaries(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	id, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	seedClaimMemory(t, &h, id)
	other := dbfx.User(t, "Runtime colleague", "privacy-"+plaza.NewID()+"@example.test")
	a, err := h.Queries.GetAgent(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	rt, err := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	rt.Metadata = []byte(`{"capabilities":["seeyon-agent-memory-v2","seeyon-private-task-memory-v1"]}`)
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2")
	newTask := func(user string, extras testutil.Cols) db.AgentTaskQueue {
		t.Helper()
		c := testutil.Cols{"runtime_id": runtimeID, "originator_user_id": user, "accountable_user_id": user}
		for k, v := range extras {
			c[k] = v
		}
		row, e := h.Queries.GetAgentTask(ctx, parseUUID(dbfx.Task(t, id, c)))
		if e != nil {
			t.Fatal(e)
		}
		return row
	}
	previous := newTask(testUserID, testutil.Cols{"status": "completed", "work_dir": "/work/owner-private", "session_id": "private-native"})
	fresh := func() AgentTaskResponse {
		return AgentTaskResponse{WorkspaceID: testWorkspaceID, Agent: &TaskAgentData{}}
	}
	owner := fresh()
	if e := h.applySeeyonMemory(ctx, req, &previous, rt, a, &owner); e != nil || !owner.SeeyonMemory.HasPrivateEntries() {
		t.Fatalf("owner snapshot absent %v", e)
	}
	colleague := newTask(other, nil)
	for _, scope := range []string{testWorkspaceID, plaza.NewID()} {
		follow := fresh()
		follow.WorkspaceID = scope
		follow.PriorWorkDir = previous.WorkDir.String
		if e := h.applySeeyonMemory(ctx, req, &colleague, rt, a, &follow); e != nil || follow.PriorWorkDir != "" || follow.SeeyonMemory.HasPrivateEntries() {
			t.Fatalf("private workdir resumed %q, scope=%s err=%v", follow.PriorWorkDir, scope, e)
		}
	}
	// Same owner trigger, different machine owner. A retry already has a frozen
	// private payload. Neither those bytes nor the old owner's native state may cross.
	foreign := rt
	foreign.OwnerID = parseUUID(other)
	retry := fresh()
	retry.PriorWorkDir = previous.WorkDir.String
	retry.PriorSessionID = previous.SessionID.String
	if e := h.applySeeyonMemory(ctx, req, &previous, foreign, a, &retry); e != nil || retry.SeeyonMemory.HasPrivateEntries() || retry.PriorWorkDir != "" || retry.PriorSessionID != "" {
		t.Fatalf("foreign runtime received owner context: %v", e)
	}
	next := fresh()
	next.PriorSessionID = previous.SessionID.String
	if e := h.applySeeyonMemory(ctx, req, &colleague, rt, a, &next); e != nil || next.PriorSessionID != "" {
		t.Fatalf("redacted snapshot lost private-history marker: %v", e)
	}

	// Final transaction uses freshly locked machine ownership after a change
	// between response assembly and handing the bytes to the daemon.
	queued := newTask(testUserID, testutil.Cols{"status": "dispatched", "dispatched_at": time.Now()})
	assembled := fresh()
	if e := h.applySeeyonMemory(ctx, req, &queued, rt, a, &assembled); e != nil || !assembled.privateMemoryRecipient {
		t.Fatalf("owner claim: %v", e)
	}
	dbfx.Exec(t, `UPDATE agent_runtime SET visibility='public',owner_id=$2 WHERE id=$1`, runtimeID, other)
	_, fail, e := h.finalizeClaimDelivery(ctx, &queued, rt, runtimeID, testWorkspaceID, &assembled, db.CreateTaskTokenParams{}, nil, false, nil)
	if e != nil || fail == nil || fail.outcome != "error_agent_runtime_changed" {
		t.Fatalf("owner flip gate: failure=%+v err=%v", fail, e)
	}

	dbfx.Exec(t, `UPDATE agent_runtime SET owner_id=$2 WHERE id=$1`, runtimeID, testUserID)

	// An earlier v2 client can use managed scratch space, but cannot safely
	// write private snapshots into an in-place project checkout.
	onProject := fresh()
	onProject.ProjectResources = []ProjectResourceData{{ResourceType: "local_directory", ResourceRef: []byte(`{"daemon_id":"` + rt.DaemonID.String + `","local_path":"/work/fixture","execution_mode":"in_place"}`)}}
	projectTask := newTask(testUserID, nil)
	err = h.applySeeyonMemory(ctx, req, &projectTask, rt, a, &onProject)
	var api *plaza.APIError
	if !errors.As(err, &api) || api.Code != "memory_runtime_upgrade_required" {
		t.Fatalf("unsafe old file writer allowed: %v", err)
	}
	req.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2,"+agentmemory.PrivateTaskFilesCapability)
	if e := h.applySeeyonMemory(ctx, req, &projectTask, rt, a, &onProject); e != nil || !onProject.SeeyonMemory.HasPrivateEntries() {
		t.Fatalf("isolated file writer rejected: %v", e)
	}
}

func TestSeeyonTransferredOwnerCannotResumePrivateUpload(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	id, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	seedClaimMemory(t, &h, id)
	dbfx.Exec(t, `UPDATE seeyon_agent_memory SET data=data||jsonb_build_object('source_type','upload','source_file','duty-review.md','updated_by',$2::text) WHERE scope_id=$1`, id, testUserID)
	a, e := h.Queries.GetAgent(ctx, parseUUID(id))
	if e != nil {
		t.Fatal(e)
	}
	rt, e := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
	if e != nil {
		t.Fatal(e)
	}
	rt.Metadata = []byte(`{"capabilities":["seeyon-agent-memory-v2","seeyon-private-task-memory-v1"]}`)
	makeTask := func(user string, extra testutil.Cols) db.AgentTaskQueue {
		fields := testutil.Cols{"runtime_id": runtimeID, "originator_user_id": user, "accountable_user_id": user}
		for k, v := range extra {
			fields[k] = v
		}
		task, e := h.Queries.GetAgentTask(ctx, parseUUID(dbfx.Task(t, id, fields)))
		if e != nil {
			t.Fatal(e)
		}
		return task
	}
	const session, dir = "former-owner-native", "/test/private-former-owner"
	prior := makeTask(testUserID, testutil.Cols{"status": "completed", "session_id": session, "work_dir": dir})
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2,seeyon-private-task-memory-v1")
	response := func() AgentTaskResponse {
		return AgentTaskResponse{Agent: &TaskAgentData{}, WorkspaceID: testWorkspaceID}
	}
	earlier := response()
	if err := h.applySeeyonMemory(ctx, req, &prior, rt, a, &earlier); err != nil || !earlier.SeeyonMemory.HasPrivateEntries() {
		t.Fatalf("expected a private prior delivery: %v", err)
	}
	// The source can disappear while the provider still retains its original session.
	dbfx.Exec(t, `DELETE FROM seeyon_agent_memory WHERE scope_id=$1`, id)
	other := dbfx.User(t, "New runtime owner", "transfer-"+plaza.NewID()+"@example.test")
	dbfx.Member(t, testWorkspaceID, other, "admin")
	dbfx.Exec(t, `UPDATE agent SET owner_id=$2 WHERE id=$1`, id, other)
	dbfx.Exec(t, `UPDATE agent_runtime SET owner_id=$2 WHERE id=$1`, runtimeID, other)
	a.OwnerID = parseUUID(other)
	rt.OwnerID = a.OwnerID
	next := makeTask(other, nil)
	for _, capabilities := range []string{"seeyon-agent-memory-v2,seeyon-private-task-memory-v1", ""} {
		req.Header.Set("X-Client-Capabilities", capabilities)
		for _, ptr := range []struct{ s, d string }{{session, ""}, {"", dir}} {
			follow := response()
			follow.PriorSessionID, follow.PriorWorkDir = ptr.s, ptr.d
			if err := h.applySeeyonMemory(ctx, req, &next, rt, a, &follow); err != nil || follow.PriorSessionID != "" || follow.PriorWorkDir != "" || !follow.PriorSessionResumeUnavailable || follow.SeeyonMemory.HasPrivateEntries() {
				t.Fatalf("transferred recipient reused private state: %v", err)
			}
		}
	}
	// A confirmed continuation belonging to today's recipient still works.
	own := makeTask(other, testutil.Cols{"status": "completed", "session_id": "current-owner-native", "work_dir": "/test/current-owner"})
	allowed := response()
	allowed.PriorSessionID, allowed.PriorWorkDir = own.SessionID.String, own.WorkDir.String
	req.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2")
	if err := h.applySeeyonMemory(ctx, req, &next, rt, a, &allowed); err != nil || allowed.PriorSessionID != own.SessionID.String || allowed.PriorWorkDir != own.WorkDir.String {
		t.Fatalf("legitimate continuation lost: %v", err)
	}
}

func TestSeeyonUnownedUserAgentContinuationDoesNotFailSQL(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	id, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	dbfx.Exec(t, `UPDATE agent SET owner_id=NULL WHERE id=$1`, id)
	a, err := h.Queries.GetAgent(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	if a.OwnerID.Valid {
		t.Fatal("expected unowned agent")
	}
	rt, err := h.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Task(t, id, testutil.Cols{"runtime_id": runtimeID, "originator_user_id": testUserID, "accountable_user_id": testUserID, "status": "completed", "session_id": "unowned-prior-session", "work_dir": "/work/unowned"})
	taskRow, err := h.Queries.GetAgentTask(ctx, parseUUID(dbfx.Task(t, id, testutil.Cols{"runtime_id": runtimeID, "originator_user_id": testUserID, "accountable_user_id": testUserID})))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2,seeyon-private-task-memory-v1")
	resp := AgentTaskResponse{Agent: &TaskAgentData{}, WorkspaceID: testWorkspaceID, PriorSessionID: "unowned-prior-session", PriorWorkDir: "/work/unowned"}
	if err := h.applySeeyonMemory(ctx, req, &taskRow, rt, a, &resp); err != nil {
		t.Fatalf("unowned user-kind agent failed continuation check: %v", err)
	}
	if resp.PriorSessionID != "unowned-prior-session" || resp.PriorWorkDir != "/work/unowned" || resp.PriorSessionResumeUnavailable {
		t.Fatalf("clean unowned agent continuation should remain usable, got session=%q workdir=%q unavailable=%v", resp.PriorSessionID, resp.PriorWorkDir, resp.PriorSessionResumeUnavailable)
	}

	// An unowned agent with an ambiguous NULL originator in prior history must be isolated without SQL 22P02.
	dbfx.Task(t, id, testutil.Cols{"runtime_id": runtimeID, "originator_user_id": nil, "accountable_user_id": nil, "status": "completed", "session_id": "unowned-ambiguous-session", "work_dir": "/work/unowned-ambiguous"})
	isolated := AgentTaskResponse{Agent: &TaskAgentData{}, WorkspaceID: testWorkspaceID, PriorSessionID: "unowned-ambiguous-session", PriorWorkDir: "/work/unowned-ambiguous"}
	if err := h.applySeeyonMemory(ctx, req, &taskRow, rt, a, &isolated); err != nil {
		t.Fatalf("unowned user-kind agent failed ambiguous continuation check: %v", err)
	}
	if isolated.PriorSessionID != "" || isolated.PriorWorkDir != "" || !isolated.PriorSessionResumeUnavailable {
		t.Fatalf("ambiguous unowned continuation was not isolated: session=%q workdir=%q unavailable=%v", isolated.PriorSessionID, isolated.PriorWorkDir, isolated.PriorSessionResumeUnavailable)
	}
}
