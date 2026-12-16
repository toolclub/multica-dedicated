package handler

import (
	"context"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"net/http"
	"testing"
)

func TestSeeyonMikaCanMoveToPublicButNotForeignPrivateRuntime(t *testing.T) {
	ctx := context.Background()
	b := dbfx.User(t, "Public runtime B", uuid.NewString()+"@test.invalid")
	dbfx.Member(t, testWorkspaceID, b, "admin")
	source := createClaimReclaimRuntime(t, ctx, "A source")
	target := createClaimReclaimRuntime(t, ctx, "B target")
	dbfx.Exec(t, "UPDATE agent_runtime SET owner_id=$1,visibility='private',daemon_id='public-mika' WHERE id=$2", b, target)
	id, issue := createClaimReclaimAgentAndIssue(t, ctx, source, "Shared Mika")
	dbfx.Exec(t, "UPDATE agent SET system_key='mika',owner_id=$1 WHERE id=$2", testUserID, id)
	update := func(user string) *http.Request {
		return withURLParam(newRequestAs(user, "PUT", "/api/agents/"+id, map[string]any{"runtime_id": target}), "id", id)
	}
	testutil.Call(t, testHandler.UpdateAgent, update(testUserID)).Want(403)
	// The runtime owner being an admin must not save a binding that execution rejects.
	testutil.Call(t, testHandler.UpdateAgent, update(b)).Want(403)
	dbfx.Exec(t, "UPDATE agent_runtime SET visibility='public' WHERE id=$1", target)
	testutil.Call(t, testHandler.UpdateAgent, update(testUserID)).Want(200)
	taskID := seedQueuedIssueTask(t, ctx, id, target, issue)
	request := withURLParam(newDaemonTokenRequest("POST", "/api/daemon/runtimes/"+target+"/tasks/claim", nil, testWorkspaceID, "public-mika"), "runtimeId", target)
	request = request.WithContext(middleware.WithDaemonTokenOwnerID(request.Context(), b))
	var result struct {
		Task *AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, request).Want(200).JSON(&result)
	if result.Task == nil || result.Task.ID != taskID {
		t.Fatalf("cross-owner public task not delivered: %+v", result)
	}
	var owner string
	dbfx.QueryRow(t, "SELECT owner_id::text FROM agent WHERE id=$1", id).Scan(&owner)
	if owner != testUserID {
		t.Fatal("rebinding changed Mika owner")
	}
}
