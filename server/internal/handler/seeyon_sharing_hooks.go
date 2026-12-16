// 共享治理在 handler 侧的粘合：治理通知的实时推送。
// 本文件是 fork 专属文件（不是社区文件），社区文件里只留一行调用。 by AI.Coding
package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// PublishInboxItem 把一条治理通知推到实时通道。与其它收件箱通知一致：
// 客户端收到 inbox:new 后重新拉取列表，因此载荷只需带上条目本身。
// 导出是给 router.go 注入 sharing.Register 用的。
func (h *Handler) PublishInboxItem(item db.InboxItem) {
	details := json.RawMessage(item.Details)
	if len(details) == 0 {
		details = json.RawMessage("{}")
	}
	h.publish(protocol.EventInboxNew, uuidToString(item.WorkspaceID), "system", "", map[string]any{
		"item": map[string]any{
			"id":             util.UUIDToString(item.ID),
			"workspace_id":   util.UUIDToString(item.WorkspaceID),
			"recipient_type": item.RecipientType,
			"recipient_id":   util.UUIDToString(item.RecipientID),
			"type":           item.Type,
			"severity":       item.Severity,
			"issue_id":       nil,
			"title":          item.Title,
			"body":           util.TextToPtr(item.Body),
			"read":           item.Read,
			"archived":       item.Archived,
			"created_at":     util.TimestampToString(item.CreatedAt),
			"actor_type":     util.TextToPtr(item.ActorType),
			"actor_id":       util.UUIDToPtr(item.ActorID),
			"details":        details,
		},
	})
}

// seeyonClaimForeignAgentPolicyDenial 是领取侧的最后一个闸门（spec AD-2）：
// 任务上下文属于接收工作区、而智能体属于发布方时，接收方把
// workspace.settings.foreign_agent_policy 置为 deny 必须能拦住**已排队**的任务。
//
// 取消而不是静默丢弃：任务状态与 error 字段留下可读原因，daemon 侧同时记一条
// warn 日志。读设置失败按 allow 处理（与 sharing.ParsePolicy 的缺省一致），因为
// 数据库抖动不该把整区外来智能体停掉。
func (h *Handler) seeyonClaimForeignAgentPolicyDenial(ctx context.Context, task *db.AgentTaskQueue, agent db.Agent, resolvedWorkspaceID string) *claimBuildFailure {
	if task == nil || resolvedWorkspaceID == "" || !agent.WorkspaceID.Valid ||
		util.UUIDToString(agent.WorkspaceID) == resolvedWorkspaceID {
		return nil
	}
	wsUUID, err := util.ParseUUID(resolvedWorkspaceID)
	if err != nil {
		return nil
	}
	ws, err := h.Queries.GetWorkspace(ctx, wsUUID)
	if err != nil {
		slog.WarnContext(ctx, "task claim: load workspace policy failed; allowing claim",
			"task_id", util.UUIDToString(task.ID),
			"workspace_id", resolvedWorkspaceID,
			"error", err,
		)
		return nil
	}
	if !sharing.PolicyDenies(sharing.ParsePolicy(ws.Settings)) {
		return nil
	}
	h.Metrics.RecordSharingAdmission("deny", sharing.ReasonPolicyDeny)
	slog.WarnContext(ctx, "task claim: workspace foreign agent policy denies this run, cancelling task",
		"task_id", util.UUIDToString(task.ID),
		"agent_id", util.UUIDToString(agent.ID),
		"agent_workspace_id", util.UUIDToString(agent.WorkspaceID),
		"workspace_id", resolvedWorkspaceID,
	)
	const message = "This task was cancelled: the workspace now blocks foreign agents (foreign_agent_policy=deny)."
	if _, cerr := h.TaskService.CancelTaskWithReason(ctx, task.ID, message, sharing.ReasonPolicyDeny); cerr != nil {
		// Preserve the claim for redelivery: the policy still denies it, but
		// leaving it dispatched lets the stale-claim reaper settle it later
		// instead of stranding a row whose cancellation silently failed.
		slog.ErrorContext(ctx, "task claim: cancel after workspace policy denial failed",
			"task_id", util.UUIDToString(task.ID),
			"workspace_id", resolvedWorkspaceID,
			"error", cerr,
		)
	}
	return &claimBuildFailure{
		outcome: "error_foreign_agent_policy",
		status:  http.StatusConflict,
		message: "task workspace policy denies foreign agents",
	}
}

// canRevokeAgentShare 判断调用者能否删掉一条共享记录（spec R2：撤销是双向的）。
//
// 允许的两侧：发布方（智能体 owner，或发布方工作区的 owner/admin）与接收方
// 工作区的 owner/admin。receiverSide 为真表示这次是接收方在移除——那种情况下
// 发布方要收到"共享已失效"的通知；发布方自己撤销则不必通知自己。
func (h *Handler) canRevokeAgentShare(r *http.Request, agent db.Agent, targetWorkspaceID string) (allowed, receiverSide bool) {
	userID := requestUserID(r)
	if userID == "" {
		return false, false
	}
	if uuidToString(agent.OwnerID) == userID {
		return true, false
	}
	if uuidToString(agent.WorkspaceID) == targetWorkspaceID {
		// 发布方工作区里的 owner/admin 撤销自己发出的共享。
		if member, err := h.getWorkspaceMember(r.Context(), userID, targetWorkspaceID); err == nil &&
			roleAllowed(member.Role, "owner", "admin") {
			return true, false
		}
		return false, false
	}
	if member, err := h.getWorkspaceMember(r.Context(), userID, targetWorkspaceID); err == nil &&
		roleAllowed(member.Role, "owner", "admin") {
		return true, true
	}
	// 发布方 owner/admin 也管得着（跨工作区时仍以智能体归属工作区的角色判断）。
	if member, err := h.getWorkspaceMember(r.Context(), userID, uuidToString(agent.WorkspaceID)); err == nil &&
		roleAllowed(member.Role, "owner", "admin") {
		return true, false
	}
	return false, false
}

// seeyonMcpSnapshot 把"实际生效的外部配置"折叠成一份可比较的快照：智能体行 +
// 绑定且启用的 workspace MCP server 配置。claim 时就是这么合并的（daemon 把
// server config 并进 mcp_config），因此凭据接触面与变量引用都必须按这份"生效
// 配置"算 —— 否则改了绑定、智能体行没变，会被判成"什么都没改"。
//
// 只用于通知比较，不落库；返回的是智能体行副本（ID/名字/工作区不变）。
func (h *Handler) seeyonMcpSnapshot(ctx context.Context, agent db.Agent) agentsecret.Settings {
	settings, err := h.AgentSecrets.Settings(agent)
	if err != nil {
		return agentsecret.Settings{}
	}
	bound, err := h.Queries.ListEnabledAgentMcpServers(ctx, agent.ID)
	if err != nil {
		return agentsecret.Settings{}
	}
	var configs [][]byte
	for _, server := range bound {
		config, err := h.boundMcpServerConfig(agent.ID, server)
		if err != nil {
			return agentsecret.Settings{}
		}
		configs = append(configs, config)
	}
	settings.McpConfig = sharing.MergeMCPConfigs(settings.McpConfig, configs)
	return settings
}

func (h *Handler) seeyonNotifyMcpBindingChange(ctx context.Context, before agentsecret.Settings, raw db.Agent, actorUserID pgtype.UUID) {
	if !before.ID.Valid {
		return
	}
	after := h.seeyonMcpSnapshot(ctx, raw)
	sharing.NewNotifier(h.Queries, h.PublishInboxItem).SharedAgentChanged(ctx, before, after, actorUserID)
}

func (h *Handler) notifySharedAgentChanged(ctx context.Context, before, after db.Agent, actorUserID pgtype.UUID) {
	previous, err := h.AgentSecrets.Settings(before)
	if err != nil {
		return
	}
	updated, err := h.AgentSecrets.Settings(after)
	if err != nil {
		return
	}
	sharing.NewNotifier(h.Queries, h.PublishInboxItem).SharedAgentChanged(ctx, previous, updated, actorUserID)
}

// seeyonBoundMcpConfigs 批量取"绑定且启用"的 workspace MCP server 配置，按智能体
// 分桶。治理清单与成员侧投影都要按"生效配置"推导接触面/变量（claim 时这些配置会
// 被合并进 mcp_config），漏掉就会少报凭据去向、也会把"其实缺变量"显示成可用。
func (h *Handler) seeyonBoundMcpConfigs(ctx context.Context, agentIDs []pgtype.UUID) map[string][][]byte {
	out := make(map[string][][]byte, len(agentIDs))
	if len(agentIDs) == 0 {
		return out
	}
	rows, err := h.Queries.ListEnabledAgentMcpServerConfigsByAgentIDs(ctx, agentIDs)
	if err != nil {
		// 尽力而为：读不到绑定配置就按"没有绑定"推导，治理清单少一列好过整张失败。
		slog.WarnContext(ctx, "seeyon: load bound mcp server configs failed", "error", err)
		return out
	}
	for _, row := range rows {
		config, err := h.AgentSecrets.BoundServer(row)
		if err != nil || len(config) == 0 {
			continue
		}
		id := uuidToString(row.AgentID)
		out[id] = append(out[id], config)
	}
	return out
}

// seeyonUsageFact 是某个智能体在某个工作区里的用量事实（时间戳已格式化）。
type seeyonUsageFact struct {
	lastUsedAt    string
	lastFailureAt string
}

// seeyonUsageFacts 把用量聚合结果按智能体索引，只保留目标工作区那一行。
func seeyonUsageFacts(rows []db.ListAgentShareTaskUsageRow, workspaceID string) map[string]seeyonUsageFact {
	out := make(map[string]seeyonUsageFact, len(rows))
	for _, row := range rows {
		if util.UUIDToString(row.ContextWorkspaceID) != workspaceID {
			continue
		}
		fact := seeyonUsageFact{}
		if row.LastUsedAt.Valid {
			fact.lastUsedAt = row.LastUsedAt.Time.UTC().Format(time.RFC3339)
		}
		if row.LastFailureAt.Valid {
			fact.lastFailureAt = row.LastFailureAt.Time.UTC().Format(time.RFC3339)
		}
		out[util.UUIDToString(row.AgentID)] = fact
	}
	return out
}

// seeyonMemberFacts 汇总成员侧投影所需的运行期事实。
func (h *Handler) seeyonMemberFacts(agent db.Agent, bound [][]byte, availability string, usage map[string]seeyonUsageFact) sharing.MemberFacts {
	fact := usage[util.UUIDToString(agent.ID)]
	return sharing.MemberFacts{
		RuntimeAvailability: availability,
		LastUsedAt:          fact.lastUsedAt,
		LastFailureAt:       fact.lastFailureAt,
		// 含绑定 server 引用的变量名：claim 时这些引用也会被解析，漏掉就会把
		// "其实缺变量跑不动"显示成"可用"。
		EffectiveRefs: variables.MergeRefs(h.requiredVariableNames(agent), variables.CollectRefsFromConfigs(bound...)),
	}
}

// seeyonReasonAt 给不可用原因配一个时间戳（spec FR9 原因新鲜度）：运行期不可用
// 优先用最近一次失败的时间，其余用最近一次运行的时间；没有运行记录就不给。
func seeyonReasonAt(o sharing.Outcome, facts sharing.MemberFacts) string {
	if o.Allowed {
		return ""
	}
	if o.Reason == sharing.ReasonRuntimeUnavailable && facts.LastFailureAt != "" {
		return facts.LastFailureAt
	}
	return facts.LastUsedAt
}

// seeyonAgentSnapshot 是一个智能体"改动前"的生效配置快照 + 未合并的原始行。
type seeyonAgentSnapshot struct {
	before agentsecret.Settings
	raw    db.Agent
}

// seeyonSnapshotsForMcpServer 取绑定了该 server 的智能体（及其改动前快照），
// 用于 server 被编辑/删除后通知它们的共享接收方：这两个动作会改变那些智能体的
// 生效配置，与"绑定/解绑"是同一类变更（spec FR10/FR11）。
func (h *Handler) seeyonSnapshotsForMcpServer(ctx context.Context, serverID pgtype.UUID) []seeyonAgentSnapshot {
	ids, err := h.Queries.ListAgentIDsBoundToMcpServer(ctx, serverID)
	if err != nil || len(ids) == 0 {
		if err != nil {
			slog.WarnContext(ctx, "seeyon: list agents bound to mcp server failed", "error", err)
		}
		return nil
	}
	out := make([]seeyonAgentSnapshot, 0, len(ids))
	for _, id := range ids {
		agent, aerr := h.Queries.GetAgent(ctx, id)
		if aerr != nil {
			continue
		}
		out = append(out, seeyonAgentSnapshot{before: h.seeyonMcpSnapshot(ctx, agent), raw: agent})
	}
	return out
}

// seeyonNotifyMcpServerChanged 在 server 被编辑/删除之后，逐个体通知受影响智能体
// 的接收方（凭据接触面类立即单发、其余合并）。
func (h *Handler) seeyonNotifyMcpServerChanged(ctx context.Context, snapshots []seeyonAgentSnapshot, actorUserID pgtype.UUID) {
	for _, snapshot := range snapshots {
		h.seeyonNotifyMcpBindingChange(ctx, snapshot.before, snapshot.raw, actorUserID)
	}
}

// ---------------------------------------------------------------------------
// Workspace usage: shared segment and unknown cost attribution
// (sub-requirement ③)
//
// The community dashboard queries keep only the cost narrowing (a run's cost
// counts when its runtime belongs to this workspace). Everything fork-specific
// lives here and in `pkg/db/queries/seeyon_dashboard_shared.sql`:
//
//   * attachSeeyonDashboardSharedUsageDaily / ...ByAgent attach the shared
//     usage segment (`shared_*`, usage only — no amount) onto the rows the
//     community queries already produced;
//   * GetDashboardUsageUnattributed reports the runs whose runtime row is gone,
//     i.e. runs no workspace can charge, so the page can state how many there
//     are instead of silently dropping their tokens.
//
// Attaching instead of joining keeps `task_usage.sql` free of the fork's
// shared-usage SQL; the community query stays a plain hourly aggregate.
// ---------------------------------------------------------------------------

// seeyonDailyUsageKey mirrors the grain of ListDashboardUsageDaily.
type seeyonDailyUsageKey struct {
	date     string
	provider string
	model    string
}

// seeyonAgentUsageKey mirrors the grain of ListDashboardUsageByAgent after
// restricted agents have been folded (agentID may be restrictedAgentsRowID).
type seeyonAgentUsageKey struct {
	agentID  string
	provider string
	model    string
}

// addSharedUsageDaily folds one shared-usage row into a daily response row.
// The response fields are additive because one key identifies exactly one row
// of the shared query.
func addSharedUsageDaily(dst *DashboardUsageDailyResponse, row db.ListDashboardSharedUsageDailyRow) {
	dst.SharedTaskCount += row.SharedTaskCount
	dst.SharedInputTokens += row.SharedInputTokens
	dst.SharedOutputTokens += row.SharedOutputTokens
	dst.SharedCacheReadTokens += row.SharedCacheReadTokens
	dst.SharedCacheWriteTokens += row.SharedCacheWriteTokens
}

// addSharedUsageByAgent is the by-agent counterpart of addSharedUsageDaily.
func addSharedUsageByAgent(dst *DashboardUsageByAgentResponse, row db.ListDashboardSharedUsageByAgentRow) {
	dst.SharedTaskCount += row.SharedTaskCount
	dst.SharedInputTokens += row.SharedInputTokens
	dst.SharedOutputTokens += row.SharedOutputTokens
	dst.SharedCacheReadTokens += row.SharedCacheReadTokens
	dst.SharedCacheWriteTokens += row.SharedCacheWriteTokens
}

// attachSeeyonDashboardSharedUsageDaily attaches the fork-only shared-usage
// segment by (date, provider, model). Shared rows whose group has no hourly
// row are dropped: `shared_*` annotates a subset of the totals, and the hourly
// rollup runs a few minutes behind `task_usage`, so a shared-only group would
// otherwise claim usage the totals do not contain yet.
func (h *Handler) attachSeeyonDashboardSharedUsageDaily(
	ctx context.Context,
	workspaceID pgtype.UUID,
	tz string,
	since pgtype.Timestamptz,
	projectID pgtype.UUID,
	squadScope string, squadID pgtype.UUID,
	resp []DashboardUsageDailyResponse,
) ([]DashboardUsageDailyResponse, error) {
	rows, err := h.Queries.ListDashboardSharedUsageDaily(ctx, db.ListDashboardSharedUsageDailyParams{
		WorkspaceID: workspaceID,
		Tz:          tz,
		Since:       since,
		ProjectID:   projectID,
		SquadScope:  squadScope, SquadID: squadID,
	})
	if err != nil {
		return nil, err
	}
	if len(resp) == 0 || len(rows) == 0 {
		return resp, nil
	}
	index := make(map[seeyonDailyUsageKey]int, len(resp))
	for i := range resp {
		key := seeyonDailyUsageKey{date: resp[i].Date, provider: resp[i].Provider, model: resp[i].Model}
		index[key] = i
	}
	for _, row := range rows {
		key := seeyonDailyUsageKey{
			date:     row.Date.Time.Format("2006-01-02"),
			provider: row.Provider,
			model:    row.Model,
		}
		i, ok := index[key]
		if !ok {
			continue
		}
		addSharedUsageDaily(&resp[i], row)
	}
	return resp, nil
}

// attachSeeyonDashboardSharedUsageByAgent attaches the shared segment after
// the community fold has run. Rows of restricted agents are mapped onto the
// folded bucket here rather than inside `foldRestrictedUsageByAgent`, so the
// community fold keeps its single responsibility (it never learns about the
// shared segment).
//
// A folded bucket can merge several restricted agents; their shared rows sum
// onto the same (provider, model) bucket, which is exactly how the community
// fold sums their hourly rows. As in the daily attach, a shared row with no
// matching bucket is dropped (the hourly rollup has not produced the group
// yet).
func (h *Handler) attachSeeyonDashboardSharedUsageByAgent(
	ctx context.Context,
	workspaceID pgtype.UUID,
	since pgtype.Timestamptz,
	projectID pgtype.UUID,
	squadScope string, squadID pgtype.UUID,
	restricted map[string]struct{},
	resp []DashboardUsageByAgentResponse,
) ([]DashboardUsageByAgentResponse, error) {
	rows, err := h.Queries.ListDashboardSharedUsageByAgent(ctx, db.ListDashboardSharedUsageByAgentParams{
		WorkspaceID: workspaceID,
		Since:       since,
		ProjectID:   projectID,
		SquadScope:  squadScope, SquadID: squadID,
	})
	if err != nil {
		return nil, err
	}
	if len(resp) == 0 || len(rows) == 0 {
		return resp, nil
	}
	index := make(map[seeyonAgentUsageKey]int, len(resp))
	for i := range resp {
		key := seeyonAgentUsageKey{agentID: resp[i].AgentID, provider: resp[i].Provider, model: resp[i].Model}
		index[key] = i
	}
	for _, row := range rows {
		agentID := uuidToString(row.AgentID)
		if _, hidden := restricted[agentID]; hidden {
			agentID = restrictedAgentsRowID
		}
		key := seeyonAgentUsageKey{agentID: agentID, provider: row.Provider, model: row.Model}
		i, ok := index[key]
		if !ok {
			continue
		}
		addSharedUsageByAgent(&resp[i], row)
	}
	return resp, nil
}

// DashboardUsageUnattributedResponse is the workspace's unknown-attribution
// usage in the window. No amount on purpose: this endpoint answers "how much
// ran that no one can be charged for", and pointing a number at it would be
// inventing an owner.
type DashboardUsageUnattributedResponse struct {
	TaskCount        int32 `json:"task_count"`
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

// GetDashboardUsageUnattributed — GET /api/dashboard/usage/unattributed.
//
// Runs in the window whose cost attribution is unknown: the queue's
// `runtime_id` is NULL (history unbound from a deleted runtime, migration 251)
// or points at an `agent_runtime` row that is gone. Those runs are excluded
// from every cost total (COST-9), so the usage page states their count beside
// the cost card rather than pretending they never happened.
//
// Any workspace member may read it: it carries usage, not money, matching the
// existing dashboard visibility (cost itself is member-visible there too; the
// owner/admin gate belongs to the publisher's share summary, COST-4 Delta).
func (h *Handler) GetDashboardUsageUnattributed(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.workspaceMember(w, r, workspaceID); !ok {
		return
	}
	projectID, ok := parseProjectIDParam(w, r)
	if !ok {
		return
	}
	squadScope, squadID, ok := parseSquadScopeParam(w, r)
	if !ok || !h.dashboardProjectVisible(w, r, workspaceID, projectID) {
		return
	}
	tz := h.resolveViewingTZ(r)
	// No date dimension in the response, so this must use the exact N-day
	// window the cost card shows, not the N+1 cutoff the daily rows get.
	since := h.dashboardCutoff(w, r, workspaceID, tz, 1).since
	row, err := h.Queries.GetDashboardUnattributedUsage(r.Context(), db.GetDashboardUnattributedUsageParams{
		WorkspaceID: parseUUID(workspaceID),
		Since:       since,
		ProjectID:   projectID,
		SquadScope:  squadScope, SquadID: squadID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list unknown usage attribution")
		return
	}
	writeJSON(w, http.StatusOK, DashboardUsageUnattributedResponse{
		TaskCount:        row.TaskCount,
		InputTokens:      row.InputTokens,
		OutputTokens:     row.OutputTokens,
		CacheReadTokens:  row.CacheReadTokens,
		CacheWriteTokens: row.CacheWriteTokens,
	})
}
