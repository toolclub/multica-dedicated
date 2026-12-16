package agents

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestAgentBoundWorkdirLifecycle(t *testing.T) {
	s, fx, owner, installed, rt := workspaceFileFixture(t)
	agent := fx.Agent(t, "Execution directory", rt, nil)
	other := fx.User(t, "Other owner", "other-"+NewID()+"@example.test")
	fx.Member(t, owner.WorkspaceID, other, "member")
	options := "/bound-workdir?agent_id=" + agent
	input := map[string]string{"agent_id": agent, "runtime_id": rt, "path": "relative/checkout", "expected_revision": ""}
	put := func(status int) boundWorkdirOptions {
		t.Helper()
		var out boundWorkdirOptions
		fileCall(t, s, owner, "PUT", "/bound-workdir", input, status, &out)
		return out
	}
	fileCall(t, s, owner, "GET", options, nil, 200, nil)
	put(400)
	input["path"] = "/workspace/agent"
	fileCall(t, s, Actor{UserID: other, WorkspaceID: owner.WorkspaceID}, "PUT", "/bound-workdir", input, 404, nil)
	fileCall(t, s, Actor{UserID: other, WorkspaceID: owner.WorkspaceID}, "GET", options, nil, 404, nil)
	input["agent_id"] = installed
	put(409)
	input["agent_id"] = agent
	input["runtime_id"] = NewID()
	put(409)
	input["runtime_id"] = rt
	first := put(200)
	if result := first; !result.CanBind || !result.Configured || result.Path != input["path"] {
		t.Fatalf("binding not saved: %+v", result)
	}
	if first.Revision == "" {
		t.Fatal("missing binding revision")
	}
	input["expected_revision"] = first.Revision
	input["path"] = "/workspace/second"
	second := put(200)
	input["path"] = "/workspace/third"
	put(409)
	input["path"] = ""
	put(409)
	delete(input, "expected_revision")
	put(409)
	var kept boundWorkdirOptions
	fileCall(t, s, owner, "GET", options, nil, 200, &kept)
	if kept.Revision != second.Revision || kept.Path != "/workspace/second" {
		t.Fatalf("stale save or unbind overwrote binding: %+v", kept)
	}
	input["expected_revision"] = kept.Revision
	otherRuntime := fx.Runtime(t, "Agent's other runtime", testutil.Cols{
		"provider": "codex", "runtime_mode": "local", "daemon_id": NewID(), "owner_id": owner.UserID, "workspace_id": owner.WorkspaceID,
	})
	fx.Exec(t, "UPDATE agent SET runtime_id=$1 WHERE id=$2", otherRuntime, agent)
	var stale boundWorkdirOptions
	fileCall(t, s, owner, "GET", options, nil, 200, &stale)
	if !stale.Configured || !stale.Stale || stale.RuntimeID != otherRuntime {
		t.Fatalf("changed runtime did not mark binding stale: %+v", stale)
	}
	input["path"] = ""
	put(409)
	input["runtime_id"] = stale.RuntimeID
	if result := put(200); result.Configured || result.Path != "" || result.Stale {
		t.Fatalf("stale binding not cleared: %+v", result)
	}
}
