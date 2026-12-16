// 跨工作区共享的准入回归测试：接收方拒绝、以及工作区策略禁止，都必须让调用被拒；
// 而状态为生效时同一个调用必须放行——两个方向都断言，避免"因为别的原因被拒"的假绿。
// 覆盖 spec FR2（拒绝/解除）、FR3（策略开关）、FR4（唯一准入判定）、
// FR5（经共享一律全员可调，忽略发布方 permission_mode）。 by AI.Coding
package handler

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSharedAgentAdmissionHonoursRejectionAndPolicy(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	// 发布方工作区（智能体归属）与接收方工作区（调用发生地）
	srcWS, srcOwner := seedWorkspace(t, "sharing-admission-src")
	recvWS, _ := seedWorkspace(t, "sharing-admission-recv")

	// 智能体属于发布方工作区；public_to + workspace 目标指向接收方工作区，
	// 因此在准入判定放行时它本来就该可以被接收方成员调用。
	agentID := dbfx.Agent(t, "sharing-admission-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"permission_mode": "public_to",
		"owner_id":        srcOwner,
	})
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{
		"agent_id":    agentID,
		"target_type": "workspace",
		"target_id":   recvWS,
	})
	callerID := addWorkspaceMember(t, recvWS, "sharing-admission-caller@multica.test", "member")

	agentRow, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	setShareStatus := func(status string) {
		t.Helper()
		if _, err := testPool.Exec(ctx, `
			INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (agent_id, workspace_id) DO UPDATE SET status = EXCLUDED.status
		`, agentID, recvWS, testUserID, status); err != nil {
			t.Fatalf("set share status %q: %v", status, err)
		}
	}

	// 1) 共享生效：接收方成员可以调用
	setShareStatus("active")
	if !testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("生效中的共享应当允许接收方成员调用")
	}

	// 2) 接收方拒绝：同一个调用必须被拒
	setShareStatus("rejected")
	if testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("已拒绝的共享必须拒绝调用")
	}

	// 3) 状态回到生效，但工作区策略改为禁止：仍必须被拒
	setShareStatus("active")
	if _, err := testPool.Exec(ctx, `
		UPDATE workspace SET settings = '{"foreign_agent_policy":"deny"}'::jsonb WHERE id = $1
	`, recvWS); err != nil {
		t.Fatalf("set workspace policy: %v", err)
	}
	if testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("工作区禁止外来智能体时必须拒绝调用")
	}
}

// 经共享到达即对本工作区全员可用，**忽略发布方的 permission_mode**
// （spec FR5 / grill D3 / SYSTEM-SPEC「接收工作区全员可见可用」）。
// 这条是上一轮漏掉的：回归用例只覆盖 public_to + workspace 目标，private 的分支
// 天然走不到，于是「看得见调不动」在生产上留了 4 条。
func TestSharedAgentWithPrivatePermissionIsInvocable(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	srcWS, srcOwner := seedWorkspace(t, "sharing-private-src")
	recvWS, _ := seedWorkspace(t, "sharing-private-recv")

	// 发布方默认权限（private）且没有任何 workspace 目标：除了共享记录本身，
	// 接收方拿不到任何调用凭据 —— 这正是生产上 4 条共享的形态。
	privateAgentID := dbfx.Agent(t, "sharing-private-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"permission_mode": "private",
		"visibility":      "private",
		"owner_id":        srcOwner,
	})
	callerID := addWorkspaceMember(t, recvWS, "sharing-private-caller@multica.test", "member")

	agentRow, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(privateAgentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	share := func(status string) {
		t.Helper()
		if _, err := testPool.Exec(ctx, `
			INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (agent_id, workspace_id) DO UPDATE SET status = EXCLUDED.status
		`, privateAgentID, recvWS, testUserID, status); err != nil {
			t.Fatalf("set share status %q: %v", status, err)
		}
	}

	// 1) 没有共享记录的 private 智能体：跨工作区不可调用（不是"共享"）。
	if testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("没有共享记录的私有智能体不得被跨工作区调用")
	}

	// 2) 共享生效：接收方普通成员可以调用 —— 不看 permission_mode。
	share("active")
	if !testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("经共享到达的私有智能体必须对接收方成员可调用（spec FR5）")
	}

	// 3) 拒绝后仍然拒绝：放行的是"共享生效"，不是"忽略共享状态"。
	share("rejected")
	if testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("已拒绝的共享必须拒绝调用")
	}

	// 4) 策略禁止同样优先于共享生效。
	share("active")
	if _, err := testPool.Exec(ctx, `
		UPDATE workspace SET settings = '{"foreign_agent_policy":"deny"}'::jsonb WHERE id = $1
	`, recvWS); err != nil {
		t.Fatalf("set workspace policy: %v", err)
	}
	if testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("工作区禁止外来智能体时必须拒绝调用")
	}
	if _, err := testPool.Exec(ctx, `
		UPDATE workspace SET settings = '{}'::jsonb WHERE id = $1
	`, recvWS); err != nil {
		t.Fatalf("reset workspace policy: %v", err)
	}

	// 5) 成员侧投影与闸门同一结论（FR4：同一 (智能体,工作区,调用者) 只能有一个答案）。
	//    投影走的就是 ListAgents 用的那条路（Adapter.MemberOutcome → Project）。
	share("active")
	shareRow, err := testHandler.Queries.GetAgentWorkspaceShare(ctx, db.GetAgentWorkspaceShareParams{
		AgentID: util.MustParseUUID(privateAgentID), WorkspaceID: util.MustParseUUID(recvWS),
	})
	if err != nil {
		t.Fatalf("load share: %v", err)
	}
	outcome := (&sharing.Adapter{Queries: testHandler.Queries}).MemberOutcome(
		ctx, agentRow, recvWS, callerID, sharing.PolicyAllow, &shareRow, sharing.MemberFacts{RuntimeAvailability: "online"})
	if got := sharing.Project(outcome, "").ShareStatus; got != sharing.MemberStatusAvailable {
		t.Fatalf("成员侧投影 = %q，闸门放行时必须是 available", got)
	}
	if !testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("闸门与投影结论不一致：投影说 available，闸门却拒绝")
	}
}

// W4：全局智能体（is_global）本来就对每个工作区可用，没有共享记录是常态；
// 闸门不能把它当"未共享"拒绝（claim 路径已有同样的豁免）。
func TestGlobalAgentIsInvocableWithoutShare(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	srcWS, srcOwner := seedWorkspace(t, "sharing-global-src")
	recvWS, _ := seedWorkspace(t, "sharing-global-recv")
	globalAgentID := dbfx.Agent(t, "sharing-global-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"permission_mode": "private",
		"visibility":      "private",
		"owner_id":        srcOwner,
		"is_global":       true,
	})
	callerID := addWorkspaceMember(t, recvWS, "sharing-global-caller@multica.test", "member")
	agentRow, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(globalAgentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	if !testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("全局智能体应在任意工作区可调用（W4）")
	}
	// 本区策略仍然是硬停。
	if _, err := testPool.Exec(ctx, `
		UPDATE workspace SET settings = '{"foreign_agent_policy":"deny"}'::jsonb WHERE id = $1
	`, recvWS); err != nil {
		t.Fatalf("deny policy: %v", err)
	}
	if testHandler.canInvokeAgent(ctx, agentRow, "member", callerID, callerID, recvWS) {
		t.Fatalf("工作区禁止外来智能体时，全局智能体也必须被拒")
	}
}
