// 治理通知的事件组装与合并决策。通知只发给"需要有人动一下"的对象；
// 凭据接触面类变更永不合并、立即单发（spec FR10/FR11/FR12）。 by AI.Coding
package sharing

import (
	"fmt"
	"strings"
)

// Event 是治理事件类型。
type Event string

const (
	EventShareActivated           Event = "share_activated"            // 新共享在接收方生效
	EventDefinitionChanged        Event = "definition_changed"         // 发布方修改了被共享的智能体
	EventCredentialSurfaceChanged Event = "credential_surface_changed" // 凭据接触面变化（不合并）
	EventShareRemoved             Event = "share_removed"              // 被拒绝/被移除/因策略停用
	EventAgentArchived            Event = "agent_archived"             // 发布方归档了被共享的智能体
	EventAgentRestored            Event = "agent_restored"             // 发布方恢复了归档的智能体
)

// NotifyContext 是组装通知所需的展示信息。这里刻意只放智能体、工作区与分享人：
// 通知体不得包含接收方的调用者、任务或对话内容（spec FR12）。
type NotifyContext struct {
	AgentName           string
	SourceWorkspaceName string
	TargetWorkspaceName string
	SharerName          string
	ReceiverAdmins      []string // 接收方 owner/admin 的用户 ID
	PublisherRecipients []string // 分享人 + 发布方 owner/admin 的用户 ID
	ChangeKinds         []string // 定义变更类别（变量引用、MCP 地址、运行时等）
	// PolicyDenied 表示这条共享是被接收方的"禁止外来智能体"策略停掉的，而不是
	// 被对方拒绝或移除：记录还在、策略恢复后自动恢复，重新分享反而会被拒（409）。
	PolicyDenied bool
}

// Plan 是一条待写入收件箱的通知计划。
type Plan struct {
	Event          Event
	RecipientUsers []string
	Title          string
	Body           string
	Mergeable      bool
}

// PlanNotifications 按事件给出通知计划。同一 (智能体, 工作区) 的同类事件在
// Mergeable 为真时由调用方按 24 小时窗口合并（spec FR11）。
func PlanNotifications(ev Event, ctx NotifyContext) []Plan {
	switch ev {
	case EventShareActivated:
		// 分享人账号已被删除时名字为空：正文退回到"某成员"，不留一个空洞。
		sharerName := strings.TrimSpace(ctx.SharerName)
		if sharerName == "" {
			sharerName = "某成员"
		}
		return []Plan{{
			Event:          ev,
			RecipientUsers: ctx.ReceiverAdmins,
			Title:          fmt.Sprintf("%s 已共享到本工作区", ctx.AgentName),
			Body: fmt.Sprintf("来自 %s 的 %s 分享了该智能体，成员现在可以使用。可在「外来智能体」中查看或拒绝。",
				ctx.SourceWorkspaceName, sharerName),
			Mergeable: true,
		}}
	case EventDefinitionChanged:
		return []Plan{{
			Event:          ev,
			RecipientUsers: ctx.ReceiverAdmins,
			Title:          fmt.Sprintf("%s 的配置已更新", ctx.AgentName),
			Body: fmt.Sprintf("发布方工作区 %s 修改了该智能体：%s。变更即时生效。",
				ctx.SourceWorkspaceName, joinKinds(ctx.ChangeKinds)),
			Mergeable: true,
		}}
	case EventCredentialSurfaceChanged:
		return []Plan{{
			Event:          ev,
			RecipientUsers: ctx.ReceiverAdmins,
			Title:          fmt.Sprintf("%s 的凭据去向发生变化", ctx.AgentName),
			Body: fmt.Sprintf("发布方工作区 %s 修改了外部地址或凭据注入位置（%s）。请在「外来智能体」中核对凭据接触面。",
				ctx.SourceWorkspaceName, joinKinds(ctx.ChangeKinds)),
			Mergeable: false,
		}}
	case EventAgentArchived:
		return []Plan{{
			Event:          ev,
			RecipientUsers: ctx.ReceiverAdmins,
			Title:          fmt.Sprintf("%s 已被发布方归档", ctx.AgentName),
			Body: fmt.Sprintf("发布方工作区 %s 归档了该智能体，它现在无法运行；对方恢复后会自动可用，无需重新分享。",
				ctx.SourceWorkspaceName),
			Mergeable: true,
		}}
	case EventAgentRestored:
		return []Plan{{
			Event:          ev,
			RecipientUsers: ctx.ReceiverAdmins,
			Title:          fmt.Sprintf("%s 已恢复可用", ctx.AgentName),
			Body: fmt.Sprintf("发布方工作区 %s 已恢复该智能体，成员现在可以继续使用。",
				ctx.SourceWorkspaceName),
			Mergeable: true,
		}}
	case EventShareRemoved:
		if ctx.PolicyDenied {
			// 与"被移除/被拒绝"区分开：共享记录还在，策略恢复后自动恢复，
			// 此时重新分享反而会被 409 拒掉。
			return []Plan{{
				Event:          ev,
				RecipientUsers: ctx.PublisherRecipients,
				Title:          fmt.Sprintf("共享已因 %s 的策略暂停", ctx.TargetWorkspaceName),
				Body: fmt.Sprintf("%s 已禁止外来智能体，该智能体暂不可用；对方恢复允许后自动恢复，无需重新分享。",
					ctx.TargetWorkspaceName),
				Mergeable: true,
			}}
		}
		return []Plan{{
			Event:          ev,
			RecipientUsers: ctx.PublisherRecipients,
			Title:          fmt.Sprintf("共享已从 %s 移除", ctx.TargetWorkspaceName),
			Body: fmt.Sprintf("该智能体在 %s 已不可用；你可以在智能体详情中重新分享。",
				ctx.TargetWorkspaceName),
			Mergeable: true,
		}}
	}
	return nil
}

// joinKinds 把变更类别拼成可读短语；空列表给出兜底文案。
func joinKinds(kinds []string) string {
	if len(kinds) == 0 {
		return "配置调整"
	}
	out := ""
	for i, k := range kinds {
		if i > 0 {
			out += "、"
		}
		out += k
	}
	return out
}
