package agents

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
	"testing"
)

func TestFrozenProjectMemoryCannotFollowTaskOrContinuationIntoAnotherProject(t *testing.T) {
	f, fx, a, agent, rt := workspaceFileFixture(t)
	pa, pb := fx.Project(t, "Original"), fx.Project(t, "Destination")
	ctx := context.Background()
	session, dir := "native-"+NewID(), "/work/"+NewID()
	id := fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "originator_user_id": a.UserID, "accountable_user_id": a.UserID, "session_id": session, "work_dir": dir})
	store := f.Host.(*PlatformHost).Store
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, a.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, a.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_event WHERE workspace_id=$1`, a.WorkspaceID)
	var m Memory
	fileCall(t, f, a, "POST", "/memory", memoryInput{Kind: "experience", AgentID: agent, Title: "Delivery cutoff", Content: "Rules for the original project", ProjectID: pa}, 201, &m)
	claim := func(project, viewer string) (*agentmemory.Bundle, error) {
		return store.MemoryDelivery(ctx, a.WorkspaceID, agent, a.UserID, viewer, id, project, "issue", "", "", false)
	}
	first, err := claim(pa, a.UserID)
	if err != nil || first == nil || len(first.Entries) != 1 {
		t.Fatalf("initial claim: %v", err)
	}
	wire, _ := json.Marshal(first)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(wire, &fields)
	if _, exposed := fields["scoped_project_id"]; exposed || !first.ValidDigest() {
		t.Fatal("private database marker changed the wire contract")
	}
	verify := func() {
		t.Helper()
		for _, project := range []string{pa, pb, ""} {
			wantConflict := project != pa
			result, e := claim(project, a.UserID)
			var api *APIError
			if wantConflict && (result != nil || !errors.As(e, &api) || api.Code != "memory_task_project_changed") {
				t.Fatalf("moved retry %q: %v", project, e)
			}
			if !wantConflict && (e != nil || result.Checksum != first.Checksum) {
				t.Fatalf("same project replay: %v", e)
			}
			for _, p := range [][2]string{{session, ""}, {"", dir}} {
				conflict, e := store.MemoryContinuationProjectChanged(ctx, a.WorkspaceID, agent, project, p[0], p[1])
				if e != nil || conflict != wantConflict {
					t.Fatalf("continuation %v: %v, %v", p, conflict, e)
				}
			}
		}
	}
	verify()
	// Mixed-version replay of a snapshot whose canonical sources have not changed.
	fx.Exec(t, `UPDATE seeyon_agent_memory_delivery SET data=data-'scoped_project_id' WHERE task_id=$1`, id)
	verify()
	// Redaction removes the private payload but the native session still ran with it.
	fx.Exec(t, `UPDATE seeyon_agent_memory_delivery SET data=data||jsonb_build_object('scoped_project_id',$2::text) WHERE task_id=$1`, id, pa)
	if redacted, e := claim(pa, NewID()); e != nil || len(redacted.Entries) != 0 {
		t.Fatalf("redaction: %v", e)
	}
	if conflict, e := store.MemoryContinuationProjectChanged(ctx, a.WorkspaceID, agent, pb, session, dir); e != nil || !conflict {
		t.Fatalf("lost source project after redaction: %v", e)
	}
	// Older redactions sometimes erased the entire entry list along with the
	// project context. A native continuation cannot establish its old scope.
	fx.Exec(t, `UPDATE seeyon_agent_memory_delivery SET data=data-'scoped_project_id' WHERE task_id=$1`, id)
	if conflict, e := store.MemoryContinuationProjectChanged(ctx, a.WorkspaceID, agent, pb, session, ""); e != nil || !conflict {
		t.Fatalf("unverifiable redacted history was resumable: %v", e)
	}

}

func TestFrozenUnscopedRelativeOwnerPolicyIsNotReplayed(t *testing.T) {
	entry := agentmemory.Entry{Scope: "agent", Kind: "experience", Title: "Release", Summary: agentmemory.OwnerAgentPolicySummary, Content: "本项目每次发布前都要通知甲组。"}
	b := agentmemory.Bundle{TaskID: NewID(), AgentID: NewID(), WorkspaceID: NewID(), Entries: []agentmemory.Entry{entry}}
	raw, _ := json.Marshal(b)
	var store Store
	if replay, err := store.frozenTaskMemory(context.Background(), nil, raw, b.WorkspaceID, b.AgentID, b.TaskID, NewID(), "", true, "", ""); err == nil || replay != nil {
		t.Fatal("old unscoped owner policy was promoted into a new project")
	}
}
