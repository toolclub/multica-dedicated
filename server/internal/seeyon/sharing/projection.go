// 成员侧投影：把唯一准入判定翻译成成员看得懂的三态与可行动原因，
// 挂在智能体列表/详情的响应上（spec FR7 / FR15，契约第 7 条）。 by AI.Coding
package sharing

import (
	"context"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// 成员侧状态取值（契约 7）。缺省（字段不出现）即视为 available —— 未共享的
// 本区智能体不需要这些字段，老客户端也据此保持原行为。
const (
	MemberStatusAvailable   = "available"
	MemberStatusRejected    = "rejected"
	MemberStatusUnavailable = "unavailable"
)

// MemberProjection 是响应上的四个 seeyon_share_* 字段。全零值序列化后不出现，
// 正是"缺省即 available"。
//
// 成员看的是**可行动版本**：缺变量给变量名与跳转（Actionable），精确的运行期
// 分类（额度、密钥、离线）不给成员，只在治理清单里出现（spec FR15）。
// 字段名刻意不叫 Status/Reason：它会被嵌进 handler.AgentResponse，而那里已经有
// 一个 Status（智能体的 active/archived）。encoding/json 按 Go 字段名裁决深浅，
// 同名字段会让内层这一个被整段丢掉——所以名字必须让开，标签保持契约里的 seeyon_ 前缀。
type MemberProjection struct {
	ShareStatus      string   `json:"seeyon_share_status,omitempty"`
	ShareReason      string   `json:"seeyon_share_reason,omitempty"`
	ShareReasonNames []string `json:"seeyon_share_reason_names,omitempty"`
	ShareActionable  bool     `json:"seeyon_share_actionable,omitempty"`
	// ShareReasonAt 是"最近一次相关运行"的时间（spec FR9 原因新鲜度）：让成员能
	// 判断"是被拒绝了还是发布方那边刚挂掉"。只在不可用时出现。
	ShareReasonAt string `json:"seeyon_share_reason_at,omitempty"`
}

// Project 把判定结果映射成成员侧投影。reasonAt 为空表示没有相关运行记录。
func Project(o Outcome, reasonAt string) MemberProjection {
	projection := project(o)
	if !o.Allowed && reasonAt != "" {
		projection.ShareReasonAt = reasonAt
	}
	return projection
}

// project 是 Project 的纯映射部分（不含时间戳）。
func project(o Outcome) MemberProjection {
	switch {
	case o.Allowed:
		return MemberProjection{ShareStatus: MemberStatusAvailable}
	case o.Reason == ReasonShareRejected:
		return MemberProjection{ShareStatus: MemberStatusRejected, ShareReason: ReasonShareRejected}
	case o.Reason == ReasonPolicyDeny:
		return MemberProjection{ShareStatus: MemberStatusUnavailable, ShareReason: ReasonPolicyDeny}
	case o.Reason == ReasonMissingVariables:
		return MemberProjection{
			ShareStatus:      MemberStatusUnavailable,
			ShareReason:      ReasonMissingVariables,
			ShareReasonNames: o.Names,
			ShareActionable:  true,
		}
	case o.Reason == ReasonRuntimeUnavailable:
		return MemberProjection{ShareStatus: MemberStatusUnavailable, ShareReason: ReasonRuntimeUnavailable}
	default:
		// share_missing / builtin_not_sharer：成员本不该看到这个智能体，
		// 因此不给可读原因（契约 7 的原因值域只有四类）。
		return MemberProjection{ShareStatus: MemberStatusUnavailable}
	}
}

// memberRuntimeState 把运行时的粗粒度可用性映射成不可用原因。
//
// "unstable"（状态非 online 但最近有心跳）刻意不算不可用：它还能跑，只是不稳。
// 绑定为空、或对外来运行时查不到行（运行时应已删除）都算没有可用运行时。
func memberRuntimeState(agent db.Agent, availability string) RuntimeState {
	if !agent.RuntimeID.Valid {
		return RuntimeMissing
	}
	switch availability {
	case "offline":
		return RuntimeOffline
	case "":
		return RuntimeMissing
	}
	return RuntimeOK
}

// MemberFacts 是投影所需、但不在智能体行里的运行期事实（可为零值）。
type MemberFacts struct {
	// RuntimeAvailability 是运行时的粗粒度可用性（online / unstable / offline）。
	RuntimeAvailability string
	// LastUsedAt / LastFailureAt 来自该 (智能体, 本工作区) 的用量聚合，用于
	// FR9 的"原因新鲜度"。
	LastUsedAt    string
	LastFailureAt string
	// EffectiveRefs 是智能体引用的变量名，**含**绑定并启用的 workspace MCP
	// server 引入的引用（claim 时这些引用也会被解析，漏掉就会把"其实跑不动"
	// 显示成"可用"）。
	EffectiveRefs []string
}

// MemberOutcome 装配成员侧投影所需的全部事实并给出判定。
//
// 与闸门用的 Outcome 同源（都收敛到 Decide），差别只在事实来源：这里由调用方
// 批量加载策略、共享记录与运行期事实后传入，供列表页一次问清 N 个智能体；
// 变量齐备则按查看者本人判断（"我需要先配好哪个变量"是个人问题）。
func (a *Adapter) MemberOutcome(
	ctx context.Context,
	agent db.Agent,
	viewerWorkspaceID, callerUserID, policy string,
	share *db.AgentWorkspaceShare,
	facts MemberFacts,
) Outcome {
	in := AdmissionInput{
		Policy:            policy,
		CallerWorkspaceID: viewerWorkspaceID,
		AgentWorkspaceID:  util.UUIDToString(agent.WorkspaceID),
		AgentIsBuiltin:    agent.SystemKey.Valid && agent.SystemKey.String != "",
		AgentIsGlobal:     agent.IsGlobal,
		RuntimeState:      memberRuntimeState(agent, facts.RuntimeAvailability),
	}
	if share != nil {
		in.ShareExists = true
		in.ShareStatus = share.Status
		in.CallerIsSharer = share.CreatedBy.Valid && util.UUIDToString(share.CreatedBy) == callerUserID
	}
	// 只有还能走到"变量齐备"这一层的智能体才值得查库：策略禁止、已被拒绝、
	// 内建例外都已有定论，变量名问不问都不改变结论。
	if a != nil && a.Queries != nil && in.ShareExists && in.ShareStatus != StatusRejected &&
		!(in.AgentIsBuiltin && !in.CallerIsSharer) && callerUserID != "" {
		refs := facts.EffectiveRefs
		if len(refs) == 0 {
			if settings, err := a.AgentSecrets.Settings(agent); err == nil {
				refs = variables.CollectRefs(settings)
			}
		}
		if len(refs) > 0 {
			if userID, err := util.ParseUUID(callerUserID); err == nil {
				// 读不到变量就当作"不缺失"：投影失败不该把一个可用智能体
				// 显示成不可用（闸门仍会在派发时按真实情况拒绝）。
				if missing, err := variables.MissingNames(ctx, a.Queries, userID, refs); err == nil && len(missing) > 0 {
					in.MissingVariables = missing
				}
			}
		}
	}
	return Decide(in)
}
