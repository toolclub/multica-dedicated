// 四入口准入矩阵（spec AD-1/AD-4）：同一 (agent, workspace, policy, share status,
// is_global) 在 HTTP 闸门、服务层谓词、channel 入口给出相同 allow/deny。
//
// autopilot 直派 / create_issue 与 issue wakeup 调用的就是 service.CanMemberInvokeAgent
// （见 autopilot.autopilotAdmitInvoke / issue_wakeup.authorize），所以这里对叶子做
// 矩阵断言就等于覆盖那两条入口；channel 有自己的按 id 入口，单独断言。 by AI.Coding
package handler

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

type admissionMatrixFixture struct {
	agentID       string
	publisherWS   string
	publisherUser string
	receiverWS    string
	receiverUser  string
}

// seedAdmissionMatrixAgent creates a publisher workspace with its own runtime and
// an agent that references nothing; the caller decides sharing, policy, global
// and archive state.
func seedAdmissionMatrixAgent(t *testing.T, slug string, permissionMode string) admissionMatrixFixture {
	t.Helper()
	pubWS, pubOwner := seedWorkspace(t, slug+"-pub")
	recvWS, _ := seedWorkspace(t, slug+"-recv")
	runtimeID := dbfx.Runtime(t, slug+"-runtime", testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	agentID := dbfx.Agent(t, slug+"-agent", runtimeID, testutil.Cols{
		"workspace_id":    pubWS,
		"owner_id":        pubOwner,
		"visibility":      "workspace",
		"permission_mode": permissionMode,
		"instructions":    "review please",
		"custom_env":      testutil.Raw("'{}'::jsonb"),
		"custom_args":     testutil.Raw("'[]'::jsonb"),
		"mcp_config":      []byte("[]"),
	})
	return admissionMatrixFixture{
		agentID:       agentID,
		publisherWS:   pubWS,
		publisherUser: pubOwner,
		receiverWS:    recvWS,
		receiverUser:  testUserID,
	}
}

func (f admissionMatrixFixture) share(t *testing.T, status string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (agent_id, workspace_id) DO UPDATE SET status = EXCLUDED.status
	`, f.agentID, f.receiverWS, f.publisherUser, status); err != nil {
		t.Fatalf("seed share: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2`, f.agentID, f.receiverWS)
	})
}

func (f admissionMatrixFixture) setPolicy(t *testing.T, policy string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(),
		`UPDATE workspace SET settings = jsonb_build_object('foreign_agent_policy', $1::text) WHERE id = $2`,
		policy, f.receiverWS); err != nil {
		t.Fatalf("set policy: %v", err)
	}
}

func (f admissionMatrixFixture) setGlobal(t *testing.T, global bool) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET is_global = $1 WHERE id = $2`, global, f.agentID); err != nil {
		t.Fatalf("set is_global: %v", err)
	}
}

func (f admissionMatrixFixture) setArchived(t *testing.T, archived bool) {
	t.Helper()
	value := "NULL"
	if archived {
		value = "now()"
	}
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET archived_at = `+value+` WHERE id = $1`, f.agentID); err != nil {
		t.Fatalf("set archived: %v", err)
	}
}

// verdicts resolves the same question through every entry point:
//   - http: the handler gate the ten HTTP entry points share;
//   - scheduled: the leaf autopilot direct dispatch / create_issue and issue
//     wakeup call;
//   - channel: the by-id entry the Router calls.
//
// Entry-level coverage (the real autopilot/wakeup/channel entries) lives in
// seeyon_sharing_admission_entry_test.go and the channel engine's DB tests; this
// matrix pins the three predicates to the same verdict.
func (f admissionMatrixFixture) verdicts(t *testing.T) (httpAllowed, scheduledAllowed, channelAllowed bool) {
	t.Helper()
	return f.verdictsFor(t, f.receiverUser)
}

// verdictsFor is verdicts for an explicit caller. The policy-deny case uses the
// agent OWNER as the caller so the old owner/public_to rules would have allowed
// it: only a working policy read can make that half red.
func (f admissionMatrixFixture) verdictsFor(t *testing.T, callerID string) (httpAllowed, scheduledAllowed, channelAllowed bool) {
	t.Helper()
	ctx := context.Background()
	agent, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(f.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	httpAllowed = testHandler.canInvokeAgent(ctx, agent, "member", callerID, callerID, f.receiverWS)
	scheduledAllowed = service.CanMemberInvokeAgent(ctx, testHandler.Queries, agent,
		util.MustParseUUID(callerID), util.MustParseUUID(f.receiverWS))
	channelAllowed, err = testHandler.TaskService.MemberMayInvokeAgent(ctx,
		util.MustParseUUID(f.agentID), util.MustParseUUID(callerID), util.MustParseUUID(f.receiverWS))
	if err != nil {
		t.Fatalf("channel verdict: %v", err)
	}
	return httpAllowed, scheduledAllowed, channelAllowed
}

func (f admissionMatrixFixture) assertVerdicts(t *testing.T, want bool, reason string) {
	t.Helper()
	httpAllowed, scheduledAllowed, channelAllowed := f.verdicts(t)
	if httpAllowed != want || scheduledAllowed != want || channelAllowed != want {
		t.Fatalf("%s: http=%v scheduled=%v channel=%v, want all %v",
			reason, httpAllowed, scheduledAllowed, channelAllowed, want)
	}
}

// A shared private agent is invocable by a plain member of the RECEIVING
// workspace. This is the AD-4/AC5 regression: the publisher's permission_mode no
// longer applies to the receiver, and channel previously judged membership
// against the publisher's workspace and dropped the call.
func TestSharingAdmissionMatrixSharedPrivateAllowed(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := seedAdmissionMatrixAgent(t, "admission-shared-private", "private")
	f.share(t, sharing.StatusActive)
	f.assertVerdicts(t, true, "shared private agent")
}

// Rejected is a real verdict everywhere; un-rejecting restores the call.
func TestSharingAdmissionMatrixRejected(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := seedAdmissionMatrixAgent(t, "admission-rejected", "public_to")
	f.share(t, sharing.StatusRejected)
	f.assertVerdicts(t, false, "rejected share")

	f.share(t, sharing.StatusActive)
	f.assertVerdicts(t, true, "share re-activated")
}

// The workspace policy vetoes every entry point, including a global agent (the
// receiver's only switch for one).
//
// The caller is the agent OWNER (in the publisher workspace), so the legacy
// owner/public_to rules would admit this call: the deny half can only be red
// for the right reason — Decide actually reading the policy.
func TestSharingAdmissionMatrixPolicyDeny(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := seedAdmissionMatrixAgent(t, "admission-policy-deny", "private")
	f.share(t, sharing.StatusActive)
	f.setPolicy(t, sharing.PolicyDeny)
	for _, caller := range []string{f.receiverUser, f.publisherUser} {
		httpAllowed, scheduledAllowed, channelAllowed := f.verdictsFor(t, caller)
		if httpAllowed || scheduledAllowed || channelAllowed {
			t.Fatalf("policy deny must veto caller %s: http=%v scheduled=%v channel=%v",
				caller, httpAllowed, scheduledAllowed, channelAllowed)
		}
	}

	f.setPolicy(t, sharing.PolicyAllow)
	f.assertVerdicts(t, true, "policy allow for the receiver member")
	httpAllowed, scheduledAllowed, channelAllowed := f.verdictsFor(t, f.publisherUser)
	if !httpAllowed || !scheduledAllowed || !channelAllowed {
		t.Fatalf("policy allow must admit the owner: http=%v scheduled=%v channel=%v",
			httpAllowed, scheduledAllowed, channelAllowed)
	}
}

// is_global reaches a workspace without a share row; only the policy can veto it.
func TestSharingAdmissionMatrixGlobalAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := seedAdmissionMatrixAgent(t, "admission-global", "private")
	f.setGlobal(t, true)
	f.assertVerdicts(t, true, "global agent without share")

	f.setPolicy(t, sharing.PolicyDeny)
	f.assertVerdicts(t, false, "global agent under policy deny")
}

// An archived shared agent is refused by every entry point.
func TestSharingAdmissionMatrixArchivedSharedAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := seedAdmissionMatrixAgent(t, "admission-archived", "public_to")
	f.share(t, sharing.StatusActive)
	f.setArchived(t, true)
	f.assertVerdicts(t, false, "archived shared agent")
}

// No share row and not global: the agent is not reachable from this workspace.
func TestSharingAdmissionMatrixNoShare(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := seedAdmissionMatrixAgent(t, "admission-no-share", "public_to")
	f.assertVerdicts(t, false, "no share row")
}

// Regression: a LOCAL private agent keeps the pre-convergence behaviour — only
// its owner may invoke it, and a plain workspace member may not (no admin/A2A
// bypass, no sharing branch involved).
func TestSharingAdmissionMatrixLocalPrivateUnchanged(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "admission-local-private", []byte("[]"))
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET permission_mode = 'private' WHERE id = $1`, agentID); err != nil {
		t.Fatalf("set private: %v", err)
	}
	memberID := insertTestUser(t, "admission-local-private-member@multica.test")
	if _, err := testPool.Exec(context.Background(),
		`INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')`, testWorkspaceID, memberID); err != nil {
		t.Fatalf("add member: %v", err)
	}
	ctx := context.Background()
	agent, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	if testHandler.canInvokeAgent(ctx, agent, "member", memberID, memberID, testWorkspaceID) {
		t.Fatal("a plain member must not invoke another member's private agent")
	}
	if service.CanMemberInvokeAgent(ctx, testHandler.Queries, agent,
		util.MustParseUUID(memberID), util.MustParseUUID(testWorkspaceID)) {
		t.Fatal("the scheduled-trigger leaf must also refuse a local private agent")
	}
	// The owner still can, which is what the second predicate must not break.
	if !testHandler.canInvokeAgent(ctx, agent, "member", testUserID, testUserID, testWorkspaceID) {
		t.Fatal("the owner must still invoke their own private agent")
	}
	// The channel entry agrees for a local agent (its workspace == the caller's).
	channelAllowed, err := testHandler.TaskService.MemberMayInvokeAgent(ctx,
		util.MustParseUUID(agentID), util.MustParseUUID(memberID), util.MustParseUUID(testWorkspaceID))
	if err != nil {
		t.Fatalf("channel verdict: %v", err)
	}
	if channelAllowed {
		t.Fatal("the channel entry must refuse a local private agent for a plain member")
	}
}

// OutcomeErr distinguishes "no share" (a fact) from an unreadable database: the
// former is a denial with no error, so a redelivery would not change anything.
func TestSharingOutcomeErrNoShareIsNotAnError(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := seedAdmissionMatrixAgent(t, "admission-err-semantics", "public_to")
	agent, err := testHandler.Queries.GetAgent(context.Background(), util.MustParseUUID(f.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	outcome, err := (&sharing.Adapter{Queries: testHandler.Queries}).OutcomeErr(
		context.Background(), agent, f.receiverWS, testUserID)
	if err != nil {
		t.Fatalf("no share row must not surface as an error: %v", err)
	}
	if outcome.Allowed || outcome.Reason != sharing.ReasonShareMissing {
		t.Fatalf("outcome = %+v, want share_missing", outcome)
	}
}
