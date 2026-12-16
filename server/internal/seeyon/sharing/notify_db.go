// 治理通知的落库：把 PlanNotifications 的计划写进站内收件箱，
// 并按 24 小时窗口合并同类事件（spec FR10/FR11/FR12）。 by AI.Coding
package sharing

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// 治理通知的 inbox_item type。type 是客户端渲染的一等字段，fork 专属事件一律
// 带 seeyon_ 前缀，避免与上游的取值撞名。
const (
	InboxTypeShareActivated    = "seeyon_share_activated"
	InboxTypeDefinitionChanged = "seeyon_share_definition_changed"
	InboxTypeCredentialChanged = "seeyon_share_credential_changed"
	InboxTypeShareRemoved      = "seeyon_share_removed"
	// InboxTypeAgentState 同时承载"已归档"与"已恢复"：两者是同一件事的两个方向，
	// 24 小时内反复发生应收敛成一行、以最新状态为准（spec LC-5 + design A3）。
	InboxTypeAgentState = "seeyon_share_agent_state"
)

func inboxTypeOf(ev Event) string {
	switch ev {
	case EventShareActivated:
		return InboxTypeShareActivated
	case EventDefinitionChanged:
		return InboxTypeDefinitionChanged
	case EventCredentialSurfaceChanged:
		return InboxTypeCredentialChanged
	case EventShareRemoved:
		return InboxTypeShareRemoved
	case EventAgentArchived, EventAgentRestored:
		return InboxTypeAgentState
	}
	return ""
}

// severityOf 让"需要有人动一下"的事件在收件箱里更显眼：凭据去向变化与共享失效
// 值得一眼看到，新共享与普通配置调整按普通信息处理。
func severityOf(ev Event) string {
	switch ev {
	case EventCredentialSurfaceChanged, EventShareRemoved, EventAgentArchived:
		return "attention"
	}
	return "info"
}

// NotifyScope 是一条通知的坐标：合并判定、收件箱归属与追溯都靠它（不放进正文里）。
type NotifyScope struct {
	// AgentID 是共享记录指向的智能体。
	AgentID pgtype.UUID
	// TargetWorkspaceID 是接收方工作区：接收方事件的收件箱归属，也是合并键。
	TargetWorkspaceID pgtype.UUID
	// PublisherWorkspaceID 是智能体的归属工作区：发布方事件（共享失效）
	// 的收件箱归属——收件人在那里。
	PublisherWorkspaceID pgtype.UUID
	ActorType            string
	ActorUserID          pgtype.UUID
}

// PublishFunc 把新写入的收件箱条目推给实时通道（由 handler 注入）。nil 表示不推送。
type PublishFunc func(item db.InboxItem)

// Notifier 写治理通知。所有方法都是尽力而为：通知失败只记日志，
// 绝不把已经成功的治理动作带失败（spec 的失败表里通知不是前置条件）。
type Notifier struct {
	Q       *db.Queries
	Publish PublishFunc
}

// NewNotifier 组装一个通知器。publish 可以为 nil（测试与不需要实时推送的场景）。
func NewNotifier(q *db.Queries, publish PublishFunc) *Notifier {
	return &Notifier{Q: q, Publish: publish}
}

// Notify 按计划落库，返回写入或刷新的收件箱条目（供调用方推送实时事件）。
//
// 合并规则（spec FR11）：Mergeable 的计划在同一条共享的 24 小时窗口内收敛到同
// 一行；凭据接触面类变更 Mergeable=false，永远新开一条并单独成类。
func (n *Notifier) Notify(ctx context.Context, ev Event, nctx NotifyContext, scope NotifyScope) []db.InboxItem {
	if n == nil || n.Q == nil {
		return nil
	}
	plans := PlanNotifications(ev, nctx)
	if len(plans) == 0 {
		return nil
	}
	typ := inboxTypeOf(ev)
	if typ == "" {
		return nil
	}
	out := make([]db.InboxItem, 0, len(plans))
	for _, plan := range plans {
		for _, recipient := range uniqueRecipients(plan.RecipientUsers) {
			recipientID, err := util.ParseUUID(recipient)
			if err != nil {
				continue
			}
			item, err := n.write(ctx, ev, typ, plan, recipientID, scope)
			if err != nil {
				slog.WarnContext(ctx, "governance notification failed",
					"event", string(ev), "recipient", recipient, "agent_id", util.UUIDToString(scope.AgentID), "error", err)
				continue
			}
			out = append(out, item)
			if n.Publish != nil {
				n.Publish(item)
			}
		}
	}
	return out
}

// write 写一条收件箱条目：可合并的先找 24 小时窗口内的同源条目，找到就刷新它。
func (n *Notifier) write(
	ctx context.Context,
	ev Event,
	typ string,
	plan Plan,
	recipientID pgtype.UUID,
	scope NotifyScope,
) (db.InboxItem, error) {
	agentID := util.UUIDToString(scope.AgentID)
	targetWorkspaceID := util.UUIDToString(scope.TargetWorkspaceID)
	count := 1
	if plan.Mergeable {
		existing, err := n.Q.FindMergeableGovernanceInboxItem(ctx, db.FindMergeableGovernanceInboxItemParams{
			WorkspaceID:       planWorkspaceID(ev, scope),
			RecipientID:       recipientID,
			Type:              typ,
			AgentID:           agentID,
			TargetWorkspaceID: targetWorkspaceID,
		})
		switch {
		case err == nil:
			count = existingCount(existing.Details) + 1
			details := governanceDetails(ev, agentID, targetWorkspaceID, count, plan)
			refreshed, rerr := n.Q.RefreshGovernanceInboxItem(ctx, db.RefreshGovernanceInboxItemParams{
				Title: plan.Title,
				Body:  pgtype.Text{String: plan.Body, Valid: plan.Body != ""},
				// 合并后的摘要以最新事件为准，醒目程度也要跟着走（例如先归档后恢复）。
				Severity: severityOf(ev),
				Details:  details,
				ID:       existing.ID,
			})
			if rerr == nil {
				return refreshed, nil
			}
			slog.WarnContext(ctx, "governance notification refresh failed", "error", rerr, "inbox_item_id", util.UUIDToString(existing.ID))
		case !errors.Is(err, pgx.ErrNoRows):
			// 查询失败按"没找到"处理：宁可多一条重复通知，也不要静默丢掉一条。
			slog.WarnContext(ctx, "governance notification merge lookup failed", "error", err)
		}
	}
	details := governanceDetails(ev, agentID, targetWorkspaceID, count, plan)
	item, inserted, err := inbox.Deliver(ctx, n.Q, nil, inbox.Notification{Params: db.CreateInboxItemParams{
		ID:            dbid.NewV7(),
		WorkspaceID:   planWorkspaceID(ev, scope),
		RecipientType: "member",
		RecipientID:   recipientID,
		Type:          typ,
		Severity:      severityOf(ev),
		Title:         plan.Title,
		Body:          pgtype.Text{String: plan.Body, Valid: plan.Body != ""},
		ActorType:     pgtype.Text{String: scope.ActorType, Valid: scope.ActorType != ""},
		ActorID:       scope.ActorUserID,
		Details:       details,
	}})
	if err == nil && !inserted {
		return db.InboxItem{}, pgx.ErrNoRows
	}
	return item, err
}

// governanceDetails 是通知的机器可读附注：合并判定（agent_id + target_workspace_id）、
// 次数、以及"不合并"的显式标记。正文里不放接收方的调用者、任务或对话内容（spec FR12）。
func governanceDetails(ev Event, agentID, targetWorkspaceID string, count int, plan Plan) []byte {
	payload := map[string]any{
		"agent_id":            agentID,
		"target_workspace_id": targetWorkspaceID,
		"event":               string(ev),
		"count":               count,
		"mergeable":           plan.Mergeable,
	}
	// 归档/恢复共用一种 inbox type，客户端按 state 区分两种方向。
	if state := agentStateOf(ev); state != "" {
		payload["state"] = state
	}
	if !plan.Mergeable {
		payload["immediate"] = true
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return []byte("{}")
	}
	return raw
}

// agentStateOf 把生命周期事件映射成 details.state；非生命周期事件返回空串。
func agentStateOf(ev Event) string {
	switch ev {
	case EventAgentArchived:
		return "archived"
	case EventAgentRestored:
		return "restored"
	}
	return ""
}

// existingCount 读回已合并条目的次数。
func existingCount(details []byte) int {
	if len(details) == 0 {
		return 0
	}
	var payload struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(details, &payload); err != nil {
		return 0
	}
	return payload.Count
}

// uniqueRecipients 去重并丢掉空 id：同一个人既是分享人又是 owner 时只该收一条。
func uniqueRecipients(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// planWorkspaceID 决定这条通知落在哪个工作区的收件箱里：
// 接收方事件（新共享、定义变更、接触面变更）进接收方工作区；
// 发布方事件（共享失效）进发布方工作区——收件人就在那里。
func planWorkspaceID(ev Event, scope NotifyScope) pgtype.UUID {
	if ev == EventShareRemoved {
		return scope.PublisherWorkspaceID
	}
	return scope.TargetWorkspaceID
}
