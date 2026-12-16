// 治理通知的三个触发入口：新共享生效、共享失效、发布方改了共享智能体。
// 社区文件里只留一行调用，装配（收件人、名称、来源工作区）都在这里。 by AI.Coding
package sharing

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// WorkspaceAdmins 返回工作区 owner/admin 的用户 id（治理通知的收件人）。
func (n *Notifier) WorkspaceAdmins(ctx context.Context, workspaceID pgtype.UUID) []string {
	if n == nil || n.Q == nil || !workspaceID.Valid {
		return nil
	}
	rows, err := n.Q.ListMembersWithUser(ctx, workspaceID)
	if err != nil {
		slog.WarnContext(ctx, "governance notify: list workspace admins failed", "error", err)
		return nil
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Role == "owner" || row.Role == "admin" {
			out = append(out, util.UUIDToString(row.UserID))
		}
	}
	return out
}

// PublisherRecipients 返回发布方收件人：发布方 owner/admin + 分享人（**仅当他仍是
// 发布方成员**）。
//
// 分享人可能早已离开发布方工作区、甚至账号已被删除（spec FR17 / LC-3）：把通知写进
// 一个他看不到的收件箱，等于真正该处理的人没收到，还留下一条悬空行（spec LC-4）。
func (n *Notifier) PublisherRecipients(ctx context.Context, publisherWorkspaceID, sharerID pgtype.UUID) []string {
	out := n.WorkspaceAdmins(ctx, publisherWorkspaceID)
	if sharerID.Valid && n.isWorkspaceMember(ctx, publisherWorkspaceID, sharerID) {
		out = append(out, util.UUIDToString(sharerID))
	}
	return uniqueRecipients(out)
}

// isWorkspaceMember 判断某个用户当前是否属于该工作区。账号已删除时 member 行
// 随 user 行级联消失，因此这里同时覆盖"人走了"与"账号没了"两种情形。
func (n *Notifier) isWorkspaceMember(ctx context.Context, workspaceID, userID pgtype.UUID) bool {
	if n == nil || n.Q == nil || !workspaceID.Valid || !userID.Valid {
		return false
	}
	_, err := n.Q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID:      userID,
		WorkspaceID: workspaceID,
	})
	if err == nil {
		return true
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	// 读失败不等于"人走了"：宁可多发一条（通知是尽力而为），也不要把真实的
	// 收件人静默丢掉。
	return true
}

// workspaceName 取工作区名（通知正文里的来源/目标工作区）。
func (n *Notifier) workspaceName(ctx context.Context, workspaceID pgtype.UUID) string {
	if n == nil || n.Q == nil || !workspaceID.Valid {
		return ""
	}
	ws, err := n.Q.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return ""
	}
	return ws.Name
}

// userName 取用户显示名；取不到返回空串（通知正文会因此少一个名字，而不是失败）。
func (n *Notifier) userName(ctx context.Context, userID pgtype.UUID) string {
	if n == nil || n.Q == nil || !userID.Valid {
		return ""
	}
	rows, err := n.Q.GetUsersByIDs(ctx, []pgtype.UUID{userID})
	if err != nil || len(rows) == 0 {
		return ""
	}
	return rows[0].Name
}

// ShareActivated 通知接收方 owner/admin：有一条共享在本区生效
// （新分享与"拒绝后再次分享"走同一条，spec FR2/FR10/AC2）。
// 返回写入或刷新的收件箱条目，供调用方推送实时事件。
func (n *Notifier) ShareActivated(ctx context.Context, agent db.Agent, targetWorkspaceID, sharerID, actorUserID pgtype.UUID) []db.InboxItem {
	admins := n.WorkspaceAdmins(ctx, targetWorkspaceID)
	if len(admins) == 0 {
		return nil
	}
	nctx := NotifyContext{
		AgentName:           agent.Name,
		SourceWorkspaceName: n.workspaceName(ctx, agent.WorkspaceID),
		SharerName:          n.userName(ctx, sharerID),
		ReceiverAdmins:      admins,
	}
	return n.Notify(ctx, EventShareActivated, nctx, NotifyScope{
		AgentID:              agent.ID,
		TargetWorkspaceID:    targetWorkspaceID,
		PublisherWorkspaceID: agent.WorkspaceID,
		ActorType:            "member",
		ActorUserID:          actorUserID,
	})
}

// ShareRemoved 通知发布方（分享人 + 发布方 owner/admin）：这条共享在目标
// 工作区已不可用（被拒绝 / 被移除）。只给结果，不给理由 —— 接收方为什么拒绝
// 是接收方的内部决定（spec FR10/FR12）。
func (n *Notifier) ShareRemoved(ctx context.Context, agent db.Agent, targetWorkspaceID, sharerID, actorUserID pgtype.UUID) []db.InboxItem {
	return n.shareUnavailable(ctx, agent, targetWorkspaceID, sharerID, actorUserID, false)
}

// SharePausedByPolicy 通知发布方：这条共享因接收方的"禁止外来智能体"策略暂停
// （记录还在，对方恢复允许后自动恢复；此时重新分享反而会被 409 拒掉）。
func (n *Notifier) SharePausedByPolicy(ctx context.Context, agent db.Agent, targetWorkspaceID, sharerID, actorUserID pgtype.UUID) []db.InboxItem {
	return n.shareUnavailable(ctx, agent, targetWorkspaceID, sharerID, actorUserID, true)
}

// shareUnavailable 是上面两条的共用实现；policyDenied 只换文案，收件人与合并
// 规则完全一致。
func (n *Notifier) shareUnavailable(ctx context.Context, agent db.Agent, targetWorkspaceID, sharerID, actorUserID pgtype.UUID, policyDenied bool) []db.InboxItem {
	recipients := n.PublisherRecipients(ctx, agent.WorkspaceID, sharerID)
	if len(recipients) == 0 {
		return nil
	}
	nctx := NotifyContext{
		AgentName:           agent.Name,
		SourceWorkspaceName: n.workspaceName(ctx, agent.WorkspaceID),
		TargetWorkspaceName: n.workspaceName(ctx, targetWorkspaceID),
		PublisherRecipients: recipients,
		PolicyDenied:        policyDenied,
	}
	return n.Notify(ctx, EventShareRemoved, nctx, NotifyScope{
		AgentID:              agent.ID,
		TargetWorkspaceID:    targetWorkspaceID,
		PublisherWorkspaceID: agent.WorkspaceID,
		ActorType:            "member",
		ActorUserID:          actorUserID,
	})
}

// SharedAgentChanged 通知该智能体的每个接收工作区：发布方改了配置。
// 凭据接触面类变更立即单发（不合并、单独成类），其余 24 小时内合并（spec FR11/AC9）。
//
// before/after 是同一条智能体记录在保存前后的两个版本；只改展示字段时不通知。
func (n *Notifier) SharedAgentChanged(ctx context.Context, before, after agentsecret.Settings, actorUserID pgtype.UUID) []db.InboxItem {
	if n == nil || n.Q == nil || !after.ID.Valid {
		return nil
	}
	q := n.Q
	surfaceKinds, otherKinds := ChangeKinds(before, after, deploymentHosts())
	if len(surfaceKinds) == 0 && len(otherKinds) == 0 {
		return nil
	}
	shares, err := q.ListAgentWorkspaceSharesByAgent(ctx, after.ID)
	if err != nil || len(shares) == 0 {
		if err != nil {
			slog.WarnContext(ctx, "governance notify: list shares failed", "error", err, "agent_id", util.UUIDToString(after.ID))
		}
		return nil
	}
	sourceName := n.workspaceName(ctx, after.WorkspaceID)
	out := make([]db.InboxItem, 0, len(shares))
	for _, share := range shares {
		// 已被接收方拒绝的记录：对方明确不要了，不再打扰它。
		if share.Status == StatusRejected {
			continue
		}
		admins := n.WorkspaceAdmins(ctx, share.WorkspaceID)
		if len(admins) == 0 {
			continue
		}
		scope := NotifyScope{
			AgentID:              after.ID,
			TargetWorkspaceID:    share.WorkspaceID,
			PublisherWorkspaceID: after.WorkspaceID,
			ActorType:            "member",
			ActorUserID:          actorUserID,
		}
		if len(surfaceKinds) > 0 {
			out = append(out, n.Notify(ctx, EventCredentialSurfaceChanged, NotifyContext{
				AgentName:           after.Name,
				SourceWorkspaceName: sourceName,
				ReceiverAdmins:      admins,
				ChangeKinds:         surfaceKinds,
			}, scope)...)
		}
		if len(otherKinds) > 0 {
			out = append(out, n.Notify(ctx, EventDefinitionChanged, NotifyContext{
				AgentName:           after.Name,
				SourceWorkspaceName: sourceName,
				ReceiverAdmins:      admins,
				ChangeKinds:         otherKinds,
			}, scope)...)
		}
	}
	return out
}

// AgentStateChanged 在发布方归档/恢复智能体后通知**每条生效中共享**的接收方
// owner/admin（spec LC-5）。已拒绝的共享不再打扰（对方已经明确不要了）。
// archived 为真表示刚归档，否则表示刚恢复。
func (n *Notifier) AgentStateChanged(ctx context.Context, agent db.Agent, archived bool, actorUserID pgtype.UUID) []db.InboxItem {
	if n == nil || n.Q == nil || !agent.ID.Valid {
		return nil
	}
	shares, err := n.Q.ListAgentWorkspaceSharesByAgent(ctx, agent.ID)
	if err != nil || len(shares) == 0 {
		if err != nil {
			slog.WarnContext(ctx, "governance notify: list shares failed", "error", err, "agent_id", util.UUIDToString(agent.ID))
		}
		return nil
	}
	sourceName := n.workspaceName(ctx, agent.WorkspaceID)
	ev := EventAgentRestored
	if archived {
		ev = EventAgentArchived
	}
	out := make([]db.InboxItem, 0, len(shares))
	for _, share := range shares {
		if share.Status == StatusRejected {
			continue
		}
		admins := n.WorkspaceAdmins(ctx, share.WorkspaceID)
		if len(admins) == 0 {
			continue
		}
		out = append(out, n.Notify(ctx, ev, NotifyContext{
			AgentName:           agent.Name,
			SourceWorkspaceName: sourceName,
			ReceiverAdmins:      admins,
		}, NotifyScope{
			AgentID:              agent.ID,
			TargetWorkspaceID:    share.WorkspaceID,
			PublisherWorkspaceID: agent.WorkspaceID,
			ActorType:            "member",
			ActorUserID:          actorUserID,
		})...)
	}
	return out
}
