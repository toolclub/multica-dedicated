// 领取侧工作区策略（spec AD-2）：接收方把 foreign_agent_policy 置为 deny 后，
// 已排队的共享智能体任务在领取时被取消并留下可读原因，而不是照常执行。 by AI.Coding
package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// seedClaimPolicyFixture builds the sharing shape the claim path sees: the task
// context (chat session) lives in the receiving workspace, the agent and its
// runtime live in the publisher's, and a share row connects them.
func seedClaimPolicyFixture(t *testing.T, slug string) (publisherWS, receiverWS, runtimeID, agentID, taskID string) {
	t.Helper()
	ctx := context.Background()
	publisherWS, publisherOwner := seedWorkspace(t, slug+"-pub")
	receiverWS, _ = seedWorkspace(t, slug+"-recv")
	runtimeID = dbfx.Runtime(t, slug+"-runtime", testutil.Cols{
		"workspace_id": publisherWS,
		"daemon_id":    "daemon-" + slug,
		"owner_id":     publisherOwner,
	})
	agentID = dbfx.Agent(t, slug+"-agent", runtimeID, testutil.Cols{
		"workspace_id":    publisherWS,
		"owner_id":        publisherOwner,
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, agentID, receiverWS, publisherOwner); err != nil {
		t.Fatalf("seed share: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2`, agentID, receiverWS)
	})
	sessionID := dbfx.Insert(t, "chat_session", testutil.Cols{
		"workspace_id": receiverWS,
		"agent_id":     agentID,
		"creator_id":   publisherOwner,
		"title":        slug + " chat",
		"runtime_id":   runtimeID,
	})
	taskID = dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":      runtimeID,
		"chat_session_id": sessionID,
	})
	return publisherWS, receiverWS, runtimeID, agentID, taskID
}

func claimForPolicyTest(t *testing.T, publisherWS, runtimeID, daemonID string) *testutil.Response {
	t.Helper()
	req := newDaemonTokenRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/claim", nil, publisherWS, daemonID)
	runtime, err := testHandler.Queries.GetAgentRuntime(context.Background(), parseUUID(runtimeID))
	if err != nil {
		t.Fatal(err)
	}
	req = req.WithContext(middleware.WithDaemonTokenOwnerID(req.Context(), uuidToString(runtime.OwnerID)))
	req = withURLParam(req, "runtimeId", runtimeID)
	return testutil.Call(t, testHandler.ClaimTaskByRuntime, req)
}

func loadClaimedTask(t *testing.T, taskID string) db.AgentTaskQueue {
	t.Helper()
	task, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatalf("load task: %v", err)
	}
	return task
}

func TestClaimForeignAgentPolicyDenyCancelsQueuedTask(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	publisherWS, receiverWS, runtimeID, _, taskID := seedClaimPolicyFixture(t, "claim-policy-deny")
	if _, err := testPool.Exec(context.Background(),
		`UPDATE workspace SET settings = jsonb_build_object('foreign_agent_policy', $1::text) WHERE id = $2`,
		sharing.PolicyDeny, receiverWS); err != nil {
		t.Fatalf("set policy: %v", err)
	}

	w := claimForPolicyTest(t, publisherWS, runtimeID, "daemon-claim-policy-deny")
	if w.Code != http.StatusConflict {
		t.Fatalf("claim under policy deny = %d %q, want 409", w.Code, w.Text())
	}
	task := loadClaimedTask(t, taskID)
	if task.Status != "cancelled" {
		t.Fatalf("task status = %q, want cancelled (the policy must stop the run)", task.Status)
	}
	if task.FailureReason.String != sharing.ReasonPolicyDeny {
		t.Fatalf("failure_reason = %q, want %q", task.FailureReason.String, sharing.ReasonPolicyDeny)
	}
	if !task.Error.Valid || task.Error.String == "" {
		t.Fatal("cancelled task must carry a readable reason, not a silent drop")
	}
}

func TestClaimSharedAgentWithReceiverOnlyOriginator(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	publisher, receiver, runtimeID, _, taskID := seedClaimPolicyFixture(t, "claim-receiver-only")
	starter := dbfx.User(t, "Receiver only", "claim-receiver-only@multica.test")
	dbfx.Member(t, receiver, starter, "member")
	dbfx.Exec(t, "UPDATE agent_task_queue SET originator_user_id=$2,accountable_user_id=$2,initiator_user_id=$2 WHERE id=$1", taskID, starter)
	dbfx.Exec(t, "UPDATE chat_session SET creator_id=$2 WHERE id=(SELECT chat_session_id FROM agent_task_queue WHERE id=$1)", taskID, starter)
	var out struct {
		Task *AgentTaskResponse `json:"task"`
	}
	claimForPolicyTest(t, publisher, runtimeID, "daemon-claim-receiver-only").Want(200).JSON(&out)
	if out.Task == nil || out.Task.ID != taskID || out.Task.WorkspaceID != receiver {
		t.Fatalf("shared receiver claim missing or misrouted: task=%v", loadClaimedTask(t, taskID).Status)
	}
}

func TestClaimForeignAgentPolicyAllowKeepsQueuedTask(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	publisherWS, _, runtimeID, _, taskID := seedClaimPolicyFixture(t, "claim-policy-allow")

	w := claimForPolicyTest(t, publisherWS, runtimeID, "daemon-claim-policy-allow")
	if w.Code != http.StatusOK {
		t.Fatalf("claim under policy allow = %d %q, want 200", w.Code, w.Text())
	}
	task := loadClaimedTask(t, taskID)
	if task.Status == "cancelled" {
		t.Fatalf("policy allow must not cancel the task: %+v", task)
	}
}

// A LOCAL agent's claim is untouched by the policy hook: the agent and the task
// context share a workspace, so foreign_agent_policy does not apply.
func TestClaimLocalAgentIgnoresForeignAgentPolicy(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ws := testWorkspaceID
	if _, err := testPool.Exec(context.Background(),
		`UPDATE workspace SET settings = jsonb_set(COALESCE(settings, '{}'::jsonb), '{foreign_agent_policy}', '"deny"') WHERE id = $1`, ws); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`UPDATE workspace SET settings = settings - 'foreign_agent_policy' WHERE id = $1`, ws)
	})

	runtimeID := dbfx.Runtime(t, "claim-policy-local-runtime", testutil.Cols{"daemon_id": "daemon-claim-policy-local"})
	agentID := dbfx.Agent(t, "claim-policy-local-agent", runtimeID, testutil.Cols{"visibility": "workspace", "permission_mode": "public_to"})
	issueID := dbfx.Issue(t, "Local policy task", testutil.Cols{"assignee_type": "agent", "assignee_id": agentID})
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})

	w := claimForPolicyTest(t, ws, runtimeID, "daemon-claim-policy-local")
	if w.Code != http.StatusOK {
		t.Fatalf("local agent claim under deny = %d %q, want 200", w.Code, w.Text())
	}
	if task := loadClaimedTask(t, taskID); task.Status == "cancelled" {
		t.Fatal("foreign_agent_policy must not cancel a local agent's run")
	}
}
