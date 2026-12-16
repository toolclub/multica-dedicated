// 数据库适配：把共享记录、工作区策略等事实装配成准入判定的事实快照。
// 放在 seyon 包内，社区文件只留一行挂钩（见 deploy/ldap/seeyon-development.md）。 by AI.Coding
package sharing

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Adapter 用既有的 sqlc 查询句柄装配判定输入。
type Adapter struct {
	Queries      *db.Queries
	AgentSecrets *agentsecret.Codec
}

// Allowed 是调用闸门用的一行式判定：经共享到达时是否放行。
func (a *Adapter) Allowed(ctx context.Context, agent db.Agent, callerWorkspaceID, callerUserID string) bool {
	return a.Outcome(ctx, agent, callerWorkspaceID, callerUserID).Allowed
}

// Outcome 返回完整判定结果，供需要区分原因（成员可读/治理精确）的上层使用。
//
// 读取失败按**拒绝**处理（fail-closed）：策略或共享记录读不到时，"这次能不能
// 调用"没有答案，而放行会把某个人的变量值发到发布方机器。HTTP 调用方只会看到
// 通用的 invocation_not_allowed，不会泄露内部原因。
func (a *Adapter) Outcome(ctx context.Context, agent db.Agent, callerWorkspaceID, callerUserID string) Outcome {
	out, _ := a.OutcomeErr(ctx, agent, callerWorkspaceID, callerUserID)
	return out
}

// OutcomeErr 是 Outcome 的"事实可失败"版本：判定相同，但把读取失败作为错误
// 上报。可等待下一次的持久触发（channel inbound 的平台重投、autopilot / issue
// wakeup 的下一次 tick）用这个入口，才能把"数据库暂时读不到"和"确实被拒绝"
// 分开（spec AD-1）；返回的 Outcome 仍是拒绝，调用方即使忽略错误也不会放行。
//
// 失败语义不对称是刻意的：**入口 fail-closed**（读不到 → 拒绝，宁可少一次调用），
// **领取 fail-open**（读不到 → 不取消已入队任务；入口已经把过关，取消会让一次
// 合法运行消失）。失败模式矩阵见 server/docs/specs/agent-sharing-governance.md。
//
// pgx.ErrNoRows 不是错误：没有共享记录是一个事实（撤销/未分享），判定为拒绝。
func (a *Adapter) OutcomeErr(ctx context.Context, agent db.Agent, callerWorkspaceID, callerUserID string) (Outcome, error) {
	in := AdmissionInput{
		Policy:            PolicyAllow,
		CallerWorkspaceID: callerWorkspaceID,
		AgentWorkspaceID:  util.UUIDToString(agent.WorkspaceID),
		AgentIsBuiltin:    agent.SystemKey.Valid && agent.SystemKey.String != "",
		AgentIsGlobal:     agent.IsGlobal,
		RuntimeState:      RuntimeOK,
	}
	if a == nil || a.Queries == nil || callerWorkspaceID == "" {
		return Decide(in), nil
	}
	wsUUID, err := util.ParseUUID(callerWorkspaceID)
	if err != nil {
		return Decide(in), nil
	}
	// 工作区策略：读取失败 → 拒绝（见上方失败语义）。
	ws, err := a.Queries.GetWorkspace(ctx, wsUUID)
	if err != nil {
		return Outcome{Reason: ReasonShareMissing}, fmt.Errorf("load workspace policy: %w", err)
	}
	in.Policy = ParsePolicy(ws.Settings)
	// 共享记录：不存在即视为未共享（拒绝/撤销后这里就查不到或状态为 rejected）。
	if agent.ID.Valid {
		share, err := a.Queries.GetAgentWorkspaceShare(ctx, db.GetAgentWorkspaceShareParams{
			AgentID:     agent.ID,
			WorkspaceID: wsUUID,
		})
		switch {
		case err == nil:
			in.ShareExists = true
			in.ShareStatus = share.Status
			in.CallerIsSharer = share.CreatedBy.Valid && util.UUIDToString(share.CreatedBy) == callerUserID
		case errors.Is(err, pgx.ErrNoRows):
			// No row is a fact, not a failure: the agent is not shared here.
		default:
			return Outcome{Reason: ReasonShareMissing}, fmt.Errorf("load workspace share: %w", err)
		}
	}
	return Decide(in), nil
}

// AdmitCrossWorkspaceCaller is the ONE call the service-layer predicate makes for
// an agent reached from another workspace (spec AD-1). It folds the archived
// precondition into the shared verdict so the community file stays a single
// call, and keeps every fact (policy, is_global, share status, built-in
// exception) in this package.
func (a *Adapter) AdmitCrossWorkspaceCaller(ctx context.Context, agent db.Agent, callerWorkspaceID, callerUserID string) (bool, error) {
	// Archived shared agents are refused at every entry point; Decide's input
	// contract does not carry archived and its order is frozen (spec AD-1).
	if agent.ArchivedAt.Valid {
		return false, nil
	}
	outcome, err := a.OutcomeErr(ctx, agent, callerWorkspaceID, callerUserID)
	if err != nil {
		return false, err
	}
	return outcome.Allowed, nil
}
