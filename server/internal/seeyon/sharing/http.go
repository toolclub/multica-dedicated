// 治理端点的 HTTP 层（Seeyon 专属）。路由由 router.go 一行挂钩注册；
// 鉴权只认本工作区 owner/admin（治理面不对外开放）。 by AI.Coding
package sharing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// API 承载治理端点的依赖（sqlc 查询句柄 + 收件箱实时推送 + 事务入口）。
type API struct {
	AgentSecrets *agentsecret.Codec
	Q            *db.Queries
	Publish      PublishFunc
	TX           Beginner
}

// Beginner is the transaction entry used by the policy switch. pgxpool.Pool and
// the handler's TxStarter both satisfy it; this mirrors seeyon/workflows so the
// community router only passes one extra argument.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Register 注册治理路由。router.go 里只留一行挂钩。
// 这些是绝对路径，必须挂在"工作区成员"那一层，不能挂进 /api/agents/{id} 子路由。
func Register(r chi.Router, q *db.Queries, publish PublishFunc, tx Beginner, codec *agentsecret.Codec) {
	api := &API{Q: q, Publish: publish, TX: tx, AgentSecrets: codec}
	r.Get("/api/agents/foreign", api.ListGovernance)
	r.Get("/api/agents/{agentId}/share-usage", api.ShareUsage)
	// Member-readable: owner/admin see the whole workspace, a member sees only
	// their own outbound credential use (spec CU-2).
	r.Get("/api/sharing/credential-usage", api.CredentialUsage)
	r.Get("/api/foreign-agent-policy", api.GetPolicy)
	r.Put("/api/foreign-agent-policy", api.PutPolicy)
	r.Get("/api/credential-sharing-policy", api.GetCredentialSharingPolicy)
	r.Put("/api/credential-sharing-policy", api.PutCredentialSharingPolicy)
	r.Patch("/api/agents/{agentId}/shares/{workspaceId}", api.DecideShare)
}

// writeJSON 写出 JSON 响应；编码失败只记日志，不改变已写出的状态码。
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Warn("governance response encode failed", "error", err)
	}
}

// requireAdmin 取工作区上下文并校验调用者是 owner/admin。
func (a *API) requireAdmin(w http.ResponseWriter, r *http.Request) (workspaceID string, ok bool) {
	workspaceID = middleware.WorkspaceIDFromContext(r.Context())
	member, has := middleware.MemberFromContext(r.Context())
	if workspaceID == "" || !has || (member.Role != "owner" && member.Role != "admin") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "workspace_admin_required"})
		return "", false
	}
	return workspaceID, true
}

// GetPolicy 返回本工作区策略；设置缺失或非法时按"允许"返回（spec FR3）。
func (a *API) GetPolicy(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := a.requireAdmin(w, r)
	if !ok {
		return
	}
	policy := PolicyAllow
	if ws, err := a.Q.GetWorkspace(r.Context(), util.MustParseUUID(workspaceID)); err == nil {
		policy = ParsePolicy(ws.Settings)
	} else {
		slog.WarnContext(r.Context(), "foreign agent policy: load workspace failed",
			"workspace_id", workspaceID, "error", err)
	}
	writeJSON(w, http.StatusOK, map[string]string{"policy": policy})
}

// policyRequest 是策略切换请求体。
type policyRequest struct {
	Policy  string `json:"policy"`
	Confirm bool   `json:"confirm"`
}

// affectedAgent 是预检清单里的一行：将被停用的外来智能体。
type affectedAgent struct {
	AgentID             string `json:"agent_id"`
	Name                string `json:"name"`
	SourceWorkspaceName string `json:"source_workspace_name"`
}

// affectedAutomation 是预检清单里的一条自动化：它会因为策略禁止而不再产生新任务。
type affectedAutomation struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// preflight 汇总"置为禁止"的影响面：外来智能体与依赖它们的自动化。
// 只读：策略切换本身不修改、不暂停任何自动化——准入闸门只是不再放行新任务，
// 在跑任务照常跑完（spec FR3）。
func (a *API) preflight(ctx context.Context, workspaceID string, rows []db.ListGovernanceSharesForWorkspaceRow) ([]affectedAgent, []affectedAutomation, error) {
	agents := make([]affectedAgent, 0, len(rows))
	agentIDs := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		// 只列当前生效的共享：已被拒绝/移除的不受"禁止"影响。
		if row.Status != StatusActive {
			continue
		}
		agents = append(agents, affectedAgent{
			AgentID:             util.UUIDToString(row.AgentID),
			Name:                row.AgentName,
			SourceWorkspaceName: row.SourceWorkspaceName,
		})
		agentIDs = append(agentIDs, row.AgentID)
	}
	automations := make([]affectedAutomation, 0, 4)
	if len(agentIDs) == 0 {
		return agents, automations, nil
	}
	apRows, err := a.Q.ListAutopilotsDependingOnAgents(ctx, db.ListAutopilotsDependingOnAgentsParams{
		WorkspaceID: util.MustParseUUID(workspaceID),
		AgentIds:    agentIDs,
	})
	if err != nil {
		return nil, nil, err
	}
	for _, row := range apRows {
		automations = append(automations, affectedAutomation{
			Kind: "autopilot",
			ID:   util.UUIDToString(row.ID),
			Name: row.Title,
		})
	}
	return agents, automations, nil
}

// policy switch write-phase errors keep the endpoint's existing error codes.
var (
	errPolicyLoadWorkspace = errors.New("load workspace for policy switch")
	errPolicyMergeSettings = errors.New("merge policy into workspace settings")
)

// applyPolicy writes the policy and, when it flips from deny to allow, restores
// the wakeup rules the policy had disabled — both in one transaction (WK-3).
// The workspace row lock serializes concurrent switches and makes the previous
// policy read observe the latest committed settings. On error nothing commits,
// so the endpoint can return 500 without leaving "policy allow, rules still
// off" behind.
func (a *API) applyPolicy(ctx context.Context, workspaceID string, wsUUID pgtype.UUID, policy string) (int64, error) {
	tx, err := a.TX.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	q := a.Q.WithTx(tx)
	if _, err = q.LockWorkspaceForPolicySwitch(ctx, wsUUID); err != nil {
		return 0, fmt.Errorf("%w: %v", errPolicyLoadWorkspace, err)
	}
	ws, err := q.GetWorkspace(ctx, wsUUID)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", errPolicyLoadWorkspace, err)
	}
	previous := ParsePolicy(ws.Settings)
	merged, err := WithPolicy(ws.Settings, policy)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", errPolicyMergeSettings, err)
	}
	// UpdateWorkspace's other fields are COALESCE: ID + settings only changes the policy key.
	if _, err = q.UpdateWorkspace(ctx, db.UpdateWorkspaceParams{ID: wsUUID, Settings: merged}); err != nil {
		return 0, err
	}
	var reenabled int64
	if policy == PolicyAllow && previous == PolicyDeny {
		reenabled, err = q.ReenablePolicyDisabledWakeups(ctx, wsUUID)
		if err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	if policy == PolicyAllow && previous == PolicyDeny {
		slog.InfoContext(ctx, "foreign agent policy: restored wakeup rules disabled by policy",
			"workspace_id", workspaceID, "reenabled_wakeups", reenabled)
	}
	return reenabled, nil
}

// PutPolicy 切换策略。置为禁止是破坏性动作：未带 confirm 且确有受影响项时，
// 只返回预检清单、不落库（spec FR3 / G-3）。
func (a *API) PutPolicy(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := a.requireAdmin(w, r)
	if !ok {
		return
	}
	var req policyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil ||
		(req.Policy != PolicyAllow && req.Policy != PolicyDeny) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_policy"})
		return
	}
	wsUUID := util.MustParseUUID(workspaceID)

	affected := make([]affectedAgent, 0, 4)
	automations := make([]affectedAutomation, 0, 4)
	var denyRows []db.ListGovernanceSharesForWorkspaceRow
	if req.Policy == PolicyDeny {
		rows, err := a.Q.ListGovernanceSharesForWorkspace(r.Context(), wsUUID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_load_shares"})
			return
		}
		denyRows = rows
		var err2 error
		affected, automations, err2 = a.preflight(r.Context(), workspaceID, rows)
		if err2 != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_load_automations"})
			return
		}
		if len(affected) > 0 && !req.Confirm {
			// 预检：不落库，调用方确认后重发 confirm=true。Preflight never
			// recovers wakeup rules: the policy did not change (WK-3).
			writeJSON(w, http.StatusOK, map[string]any{
				"policy":               PolicyAllow,
				"applied":              false,
				"affected_agents":      affected,
				"affected_automations": automations,
				"reenabled_wakeups":    0,
			})
			return
		}
	}

	reenabled, err := a.applyPolicy(r.Context(), workspaceID, wsUUID, req.Policy)
	if err != nil {
		code := "failed_to_update_policy"
		switch {
		case errors.Is(err, errPolicyLoadWorkspace):
			code = "failed_to_load_workspace"
		case errors.Is(err, errPolicyMergeSettings):
			code = "failed_to_merge_settings"
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": code})
		return
	}
	// seeyon: 禁止生效后告知每条被停用共享的发布方（spec FR10/FR12）。放在落库之后，
	// 通知失败不影响策略本身（通知是尽力而为的副作用）。
	if req.Policy == PolicyDeny {
		a.notifyPolicyDeny(r.Context(), denyRows, workspaceID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"policy":               req.Policy,
		"applied":              true,
		"affected_agents":      affected,
		"affected_automations": automations,
		"reenabled_wakeups":    reenabled,
	})
}

// notifyPolicyDeny 逐条告知发布方：这条共享因本区策略停用而不再产生新任务。
func (a *API) notifyPolicyDeny(ctx context.Context, rows []db.ListGovernanceSharesForWorkspaceRow, workspaceID string) {
	notifier := NewNotifier(a.Q, a.Publish)
	actor := pgtype.UUID{}
	if member, ok := middleware.MemberFromContext(ctx); ok {
		actor = member.UserID
	}
	for _, row := range rows {
		if row.Status != StatusActive {
			continue
		}
		agent, err := a.Q.GetAgent(ctx, row.AgentID)
		if err != nil {
			continue
		}
		notifier.SharePausedByPolicy(ctx, agent, util.MustParseUUID(workspaceID), row.CreatedBy, actor)
	}
}

// uuidOrNull / timeOrNull 把可空字段转成 JSON 可表达的 null。
func uuidOrNull(u pgtype.UUID) any {
	if !u.Valid {
		return nil
	}
	return util.UUIDToString(u)
}

func timeOrNull(t pgtype.Timestamptz) any {
	if !t.Valid {
		return nil
	}
	return t.Time.UTC().Format(time.RFC3339)
}

// DecideShare 是接收方 owner/admin 对一条共享的状态决策：rejected（拒绝）或
// active（解除拒绝）。幂等：重复设置同一状态只刷新决策时间；没有该记录返回 404。
// 调用工作区必须与路径里的 {workspaceId} 一致，避免跨工作区误操作（spec FR2/FR18）。
func (a *API) DecideShare(w http.ResponseWriter, r *http.Request) {
	headerWS, ok := a.requireAdmin(w, r)
	if !ok {
		return
	}
	pathWS := chi.URLParam(r, "workspaceId")
	if pathWS == "" || pathWS != headerWS {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "workspace_mismatch"})
		return
	}
	agentID := chi.URLParam(r, "agentId")
	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil ||
		(req.Status != StatusActive && req.Status != StatusRejected) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_status"})
		return
	}
	// 路径参数是客户端输入，按 AGENTS.md 的规则走 ParseUUID + 400；用 MustParseUUID
	// 会让一个畸形 id 变成 panic→500（Recoverer 兜住），而契约的失败面只有 400/403/404。
	agentUUID, err := util.ParseUUID(agentID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_agent_id"})
		return
	}
	workspaceUUID, err := util.ParseUUID(pathWS)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_workspace_id"})
		return
	}
	member, _ := middleware.MemberFromContext(r.Context())
	row, err := a.Q.SetAgentWorkspaceShareStatus(r.Context(), db.SetAgentWorkspaceShareStatusParams{
		Status:      req.Status,
		DecidedBy:   member.UserID,
		AgentID:     agentUUID,
		WorkspaceID: workspaceUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "share_not_found"})
			return
		}
		slog.ErrorContext(r.Context(), "share decision failed", "agent_id", agentID, "workspace_id", pathWS, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_decide_share"})
		return
	}
	// seeyon: 拒绝生效后告知发布方（分享人 + 发布方 owner/admin）。解除拒绝不通知
	// ——那是恢复原状，不需要有人动一下（spec FR10/FR12）。
	if row.Status == StatusRejected {
		if agent, aerr := a.Q.GetAgent(r.Context(), row.AgentID); aerr == nil {
			NewNotifier(a.Q, a.Publish).ShareRemoved(r.Context(), agent, row.WorkspaceID, row.CreatedBy, member.UserID)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"agent_id":     util.UUIDToString(row.AgentID),
		"workspace_id": util.UUIDToString(row.WorkspaceID),
		"status":       row.Status,
		"decided_by":   uuidOrNull(row.DecidedBy),
		"decided_at":   timeOrNull(row.DecidedAt),
	})
}

// ── 用量 ────────────────────────────────────────────────────────────────────
//
// 用量回答"这条共享到底被用了多少"。聚合维度是 (智能体, 上下文工作区)：
// 治理清单看"用在本区的那部分"，发布方摘要看"用在某个目标工作区的那部分"。
// 一条任务的上下文来自它挂的 issue 或 chat 会话；两者都没有时不计入任何工作区。
//
// 聚合本身在 SQL 里完成（见 ListAgentShareTaskUsage）：一个用久的智能体能攒下
// 成千上万条任务行，全拉到 Go 里只为了数个数会随使用量线性变重。

// usageKey 是聚合键：任务所属智能体与调用发生的工作区。
type usageKey struct{ agentID, workspaceID string }

// usageResponse 是契约里的用量；空桶也要给出零值形状。
// last_failure_at 是 FR9 的"原因新鲜度"：最近一次失败发生在什么时候。
type usageResponse struct {
	Calls             int `json:"calls"`
	LastUsedAt        any `json:"last_used_at"`
	LastFailureAt     any `json:"last_failure_at"`
	LastFailureReason any `json:"last_failure_reason"`
}

// indexUsage 把 SQL 聚合结果按 (智能体, 工作区) 建索引。
func indexUsage(rows []db.ListAgentShareTaskUsageRow) map[usageKey]db.ListAgentShareTaskUsageRow {
	out := make(map[usageKey]db.ListAgentShareTaskUsageRow, len(rows))
	for _, row := range rows {
		key := usageKey{
			agentID:     util.UUIDToString(row.AgentID),
			workspaceID: util.UUIDToString(row.ContextWorkspaceID),
		}
		if key.agentID == "" || key.workspaceID == "" {
			continue
		}
		out[key] = row
	}
	return out
}

// usageOf 取某个 (智能体, 工作区) 的用量；没有记录时返回零值。
func usageOf(index map[usageKey]db.ListAgentShareTaskUsageRow, agentID, workspaceID string) usageResponse {
	row, ok := index[usageKey{agentID: agentID, workspaceID: workspaceID}]
	if !ok {
		return usageResponse{}
	}
	out := usageResponse{Calls: int(row.Calls)}
	if row.LastUsedAt.Valid {
		out.LastUsedAt = row.LastUsedAt.Time.UTC().Format(time.RFC3339)
	}
	if row.LastFailureAt.Valid {
		out.LastFailureAt = row.LastFailureAt.Time.UTC().Format(time.RFC3339)
	}
	if row.LastFailureReason != "" {
		out.LastFailureReason = row.LastFailureReason
	}
	return out
}

// usageOfAgent 取某个智能体在本工作区的最近使用/失败时间（成员侧原因新鲜度用）。
// 没有运行记录时两个时间都为空。
func usageOfAgent(index map[usageKey]db.ListAgentShareTaskUsageRow, agentID, workspaceID string) (lastUsedAt, lastFailureAt string) {
	row, ok := index[usageKey{agentID: agentID, workspaceID: workspaceID}]
	if !ok {
		return "", ""
	}
	if row.LastUsedAt.Valid {
		lastUsedAt = row.LastUsedAt.Time.UTC().Format(time.RFC3339)
	}
	if row.LastFailureAt.Valid {
		lastFailureAt = row.LastFailureAt.Time.UTC().Format(time.RFC3339)
	}
	return lastUsedAt, lastFailureAt
}

// ── 治理清单（接收方 owner/admin）─────────────────────────────────────────────

// credentialTarget 复用 surface.Target 的线上形状（地址 / 注入位置 / 变量名 / 是否部署配置）。
// 单独声明别名只为让契约里的字段名在这里一眼可查。
type credentialTarget = Target

// governanceEntry 是契约 1 的一行。
type governanceEntry struct {
	AgentID                 string             `json:"agent_id"`
	Name                    string             `json:"name"`
	IsBuiltin               bool               `json:"is_builtin"`
	SourceWorkspaceID       string             `json:"source_workspace_id"`
	SourceWorkspaceName     string             `json:"source_workspace_name"`
	SharedBy                any                `json:"shared_by"`
	SharedByName            any                `json:"shared_by_name"`
	CreatedAt               string             `json:"created_at"`
	Status                  string             `json:"status"`
	DecidedBy               any                `json:"decided_by"`
	DecidedByName           any                `json:"decided_by_name"`
	DecidedAt               any                `json:"decided_at"`
	Usage                   usageResponse      `json:"usage"`
	RequiredVariables       []string           `json:"required_variables"`
	ConfiguredVariableUsers int32              `json:"configured_variable_users"`
	CredentialSurface       []credentialTarget `json:"credential_surface"`
	// Archived 表示这条共享指向的智能体已被发布方归档：记录还在，但它跑不起来。
	// 管理员据此能区分"对方删了"与"对方归档了"。
	Archived bool `json:"archived"`
	// SharerLeft 表示分享人已不是本工作区成员（或账号已不存在）。它**不改变**
	// 记录状态：普通共享的功能不依赖分享人的成员资格（spec LC-1/LC-3），
	// 只影响"这条共享是谁带进来的"这一归属信息与通知收件人。
	SharerLeft bool `json:"sharer_left"`
}

// customEnvMap 解析自定义环境变量（仅用于推导接触面，取值不外发）。
func customEnvMap(raw []byte) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}

// customArgsList 解析启动参数（同上）。
func customArgsList(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var args []string
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil
	}
	return args
}

// deploymentHosts 返回由部署配置决定的外部地址（发布方改不了的服务端代理通道）。
// 与 gitlab 代理读同一个环境变量，但这里只用于给接触面标注地址，不做连通性判断。
func deploymentHosts() []string {
	host := strings.TrimSpace(os.Getenv("MULTICA_GITLAB_HOST"))
	if host == "" {
		return nil
	}
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	host = strings.TrimSuffix(host, "/")
	if host == "" {
		return nil
	}
	return []string{host}
}

// userNames 批量取用户显示名。取不到就留空——名字缺失不该让整张清单失败。
func (a *API) userNames(ctx context.Context, ids []pgtype.UUID) map[string]string {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out
	}
	rows, err := a.Q.GetUsersByIDs(ctx, ids)
	if err != nil {
		slog.WarnContext(ctx, "governance list: load user names failed", "error", err)
		return out
	}
	for _, row := range rows {
		out[util.UUIDToString(row.ID)] = row.Name
	}
	return out
}

// nameOrNull 把用户名渲染成 JSON 可表达的 null（用户已删除时没有名字）。
func nameOrNull(names map[string]string, id pgtype.UUID) any {
	if !id.Valid {
		return nil
	}
	if name, ok := names[util.UUIDToString(id)]; ok && name != "" {
		return name
	}
	return nil
}

// ListGovernance — GET /api/agents/foreign（spec FR8）。
// 只给本工作区 owner/admin：清单里有用量、变量面与凭据接触面，成员看不到这些。
func (a *API) ListGovernance(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := a.requireAdmin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rows, err := a.Q.ListGovernanceSharesForWorkspace(ctx, util.MustParseUUID(workspaceID))
	if err != nil {
		slog.ErrorContext(ctx, "governance list failed", "workspace_id", workspaceID, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_load_shares"})
		return
	}

	// 用量：一次批量查询后在 Go 侧按 (智能体, 本工作区) 聚合。
	agentIDs := make([]pgtype.UUID, 0, len(rows))
	userIDs := make([]pgtype.UUID, 0, len(rows)*2)
	for _, row := range rows {
		agentIDs = append(agentIDs, row.AgentID)
		if row.CreatedBy.Valid {
			userIDs = append(userIDs, row.CreatedBy)
		}
		if row.DecidedBy.Valid {
			userIDs = append(userIDs, row.DecidedBy)
		}
	}
	usageIndex := map[usageKey]db.ListAgentShareTaskUsageRow{}
	// 绑定并启用的 workspace MCP server 配置：claim 时会被合并进 mcp_config，
	// 所以凭据接触面与变量面都要按"生效配置"算（spec FR8/FR13）。
	boundConfigs := map[string][][]byte{}
	if len(agentIDs) > 0 {
		usageRows, err := a.Q.ListAgentShareTaskUsage(ctx, agentIDs)
		if err != nil {
			slog.ErrorContext(ctx, "governance list: usage failed", "workspace_id", workspaceID, "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_load_usage"})
			return
		}
		usageIndex = indexUsage(usageRows)
		if cfgRows, cerr := a.Q.ListEnabledAgentMcpServerConfigsByAgentIDs(ctx, agentIDs); cerr == nil {
			for _, cfg := range cfgRows {
				config, err := a.AgentSecrets.BoundServer(cfg)
				if err != nil {
					writeJSON(w, 500, map[string]string{"error": "failed_to_load_shares"})
					return
				}
				if len(config) == 0 {
					continue
				}
				id := util.UUIDToString(cfg.AgentID)
				boundConfigs[id] = append(boundConfigs[id], config)
			}
		} else {
			slog.WarnContext(ctx, "governance list: load bound mcp configs failed", "error", cerr)
		}
	}
	names := a.userNames(ctx, userIDs)

	entries := make([]governanceEntry, 0, len(rows))
	for _, row := range rows {
		agentID := util.UUIDToString(row.AgentID)
		// 生效引用 = 智能体自己的引用 + 绑定 server 引入的引用。
		settings, err := a.AgentSecrets.SharedSettings(row)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "failed_to_load_shares"})
			return
		}
		refs := variables.MergeRefs(
			variables.CollectRefs(settings),
			variables.CollectRefsFromConfigs(boundConfigs[agentID]...),
		)
		if refs == nil {
			refs = []string{}
		}
		// 变量面：本区能把这条智能体所需变量**全部**配齐的成员数。
		// 没有变量引用时没有"配齐"可言，留 0，前端按 required_variables 决定是否展示。
		var covered int32
		if len(refs) > 0 {
			covered, err = a.Q.CountWorkspaceMembersCoveringAllVariables(ctx,
				db.CountWorkspaceMembersCoveringAllVariablesParams{
					WorkspaceID: util.MustParseUUID(workspaceID),
					Names:       refs,
				})
			if err != nil {
				slog.WarnContext(ctx, "governance list: variable coverage failed",
					"agent_id", agentID, "error", err)
			}
		}
		entries = append(entries, governanceEntry{
			AgentID:                 agentID,
			Name:                    row.AgentName,
			IsBuiltin:               row.SystemKey.Valid && row.SystemKey.String != "",
			SourceWorkspaceID:       util.UUIDToString(row.AgentWorkspaceID),
			SourceWorkspaceName:     row.SourceWorkspaceName,
			SharedBy:                uuidOrNull(row.CreatedBy),
			SharedByName:            nameOrNull(names, row.CreatedBy),
			CreatedAt:               row.CreatedAt.Time.UTC().Format(time.RFC3339),
			Status:                  row.Status,
			DecidedBy:               uuidOrNull(row.DecidedBy),
			DecidedByName:           nameOrNull(names, row.DecidedBy),
			DecidedAt:               timeOrNull(row.DecidedAt),
			Usage:                   usageOf(usageIndex, agentID, workspaceID),
			RequiredVariables:       refs,
			ConfiguredVariableUsers: covered,
			// 接触面同样按"生效配置"推导（含绑定的 server 配置）。
			CredentialSurface: DeriveSurface(
				json.RawMessage(MergeMCPConfigs(settings.McpConfig, boundConfigs[agentID])),
				customEnvMap(settings.CustomEnv),
				customArgsList(settings.CustomArgs),
				deploymentHosts(),
			),
			Archived:   row.ArchivedAt.Valid,
			SharerLeft: row.CreatedBy.Valid && !row.SharerActive,
		})
	}
	writeJSON(w, http.StatusOK, entries)
}

// ── 发布方摘要（智能体 owner 与发布方 owner/admin）──────────────────────────

// shareStatusRevoked is the publisher-summary status of a target workspace
// whose share row is gone but whose runs are not. It is a wire value of this
// summary only: the share table has no such status, because a removed share is
// a deleted row. "Gone" deliberately covers both causes — either side revoking,
// and lifecycle cleanup (a built-in share deleted when its sharer left the
// receiving workspace, `DeleteBuiltinSharesCreatedByMemberInWorkspace`) — so
// the label must not claim a user revoked it and the UI says "ended".
const shareStatusRevoked = "revoked"

// shareUsageCost is the per-target cost segment the publisher summary appends
// to each row (contract 6).
//
// Attribution (sub-requirement ③): the target workspace is the run's context
// (issue or chat); the cost side is the runtime's workspace. Tokens cover every
// run the target workspace invoked; the amount covers only runs whose runtime
// belongs to the publisher, so a run with no runtime row keeps its tokens and
// contributes no amount.
//
// Tokens and money have different visibility (spec COST-4 Delta): tokens are
// usage and reach the agent owner too; the amount is publisher owner/admin
// only. The amount fields are pointers with `omitempty`, so "not allowed to
// see" is an absent key, not a 0 that would read as free (design A4 filters
// server-side).
//
// No estimate is derived here (spec COST-6 Delta): this aggregate has no model
// dimension, so unpriced tokens are reported as tokens by the client and never
// turned into an amount.
type shareUsageCost struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`

	CostUSDTicks             *int64 `json:"cost_usd_ticks,omitempty"`
	UncostedInputTokens      *int64 `json:"uncosted_input_tokens,omitempty"`
	UncostedOutputTokens     *int64 `json:"uncosted_output_tokens,omitempty"`
	UncostedCacheReadTokens  *int64 `json:"uncosted_cache_read_tokens,omitempty"`
	UncostedCacheWriteTokens *int64 `json:"uncosted_cache_write_tokens,omitempty"`
}

// shareUsageCostOf returns the cost aggregate for one target workspace, or a
// zero value when the target has no runs. includeAmount=false (the caller is
// only the agent's owner, not a publisher owner/admin) omits the amount
// entirely while still returning the tokens.
func shareUsageCostOf(
	index map[string]db.ListAgentShareUsageCostRow,
	workspaceID string,
	includeAmount bool,
) shareUsageCost {
	row, ok := index[workspaceID]
	if !ok {
		return shareUsageCost{}
	}
	out := shareUsageCost{
		InputTokens:      row.InputTokens,
		OutputTokens:     row.OutputTokens,
		CacheReadTokens:  row.CacheReadTokens,
		CacheWriteTokens: row.CacheWriteTokens,
	}
	if !includeAmount {
		return out
	}
	cost := row.CostUsdTicks
	uncostedIn := row.UncostedInputTokens
	uncostedOut := row.UncostedOutputTokens
	uncostedRead := row.UncostedCacheReadTokens
	uncostedWrite := row.UncostedCacheWriteTokens
	out.CostUSDTicks = &cost
	out.UncostedInputTokens = &uncostedIn
	out.UncostedOutputTokens = &uncostedOut
	out.UncostedCacheReadTokens = &uncostedRead
	out.UncostedCacheWriteTokens = &uncostedWrite
	return out
}

// shareUsageEntry is one row of contract 6: one target workspace's status,
// usage and cost.
//
// Status is the live share row's status, or shareStatusRevoked for a target
// that only has history. The row set is driven by usage, not by the share
// table, so revoking a share does not erase the usage it already produced
// (COST-10). WorkspaceName is the current name of an existing workspace and an
// empty string otherwise — there is no snapshot name to fall back to.
type shareUsageEntry struct {
	WorkspaceID       string `json:"workspace_id"`
	WorkspaceName     string `json:"workspace_name"`
	Status            string `json:"status"`
	Calls             int    `json:"calls"`
	LastUsedAt        any    `json:"last_used_at"`
	LastFailureAt     any    `json:"last_failure_at"`
	LastFailureReason any    `json:"last_failure_reason"`
	// Cost attribution (sub-requirement ③): what this target workspace
	// consumed, excluding the publisher's own use.
	shareUsageCost
}

// ShareUsage — GET /api/agents/{agentId}/share-usage（spec FR14 / AC10）。
// 可见范围只到"该智能体 owner + 发布方工作区 owner/admin"：发布方其他成员看不到
// 这些用量，接收方的任何内容也不出现在这里。
func (a *API) ShareUsage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	member, has := middleware.MemberFromContext(ctx)
	if !has {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "workspace_member_required"})
		return
	}
	agentID, err := util.ParseUUID(chi.URLParam(r, "agentId"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_agent_id"})
		return
	}
	agent, err := a.Q.GetAgent(ctx, agentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "agent_not_found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_load_agent"})
		return
	}
	callerUserID := util.UUIDToString(member.UserID)
	isAgentOwner := uuidOrNull(agent.OwnerID) != nil && util.UUIDToString(agent.OwnerID) == callerUserID
	isPublisherAdmin := middleware.WorkspaceIDFromContext(ctx) == util.UUIDToString(agent.WorkspaceID) &&
		(member.Role == "owner" || member.Role == "admin")
	if !isAgentOwner && !isPublisherAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "agent_owner_or_publisher_admin_required"})
		return
	}

	shares, err := a.Q.ListAgentWorkspaceSharesByAgent(ctx, agent.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_load_shares"})
		return
	}
	// 用量按目标工作区聚合；一次查询覆盖该智能体的全部运行记录。
	usageRows, err := a.Q.ListAgentShareTaskUsage(ctx, []pgtype.UUID{agent.ID})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_load_usage"})
		return
	}
	usageIndex := indexUsage(usageRows)

	// Cost attribution (sub-requirement ③): aggregate the same runs by their
	// context workspace (the usage side). The publisher's own runs are excluded
	// in SQL; the amount alone is additionally gated on publisher owner/admin.
	// The context is not in `task_usage_hourly` (that table is keyed by the
	// agent's workspace), so this reads `task_usage` + `agent_task_queue` +
	// issue/chat instead.
	costRows, err := a.Q.ListAgentShareUsageCost(ctx, agent.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed_to_load_usage_cost"})
		return
	}
	costIndex := make(map[string]db.ListAgentShareUsageCostRow, len(costRows))
	for _, row := range costRows {
		costIndex[util.UUIDToString(row.TargetWorkspaceID)] = row
	}

	// The row set is the union of live shares and the target workspaces that
	// actually ran the agent: usage is the reason a target exists, so a
	// revoked (deleted) share must not erase the history it produced
	// (COST-10). Targets found only in the run history are emitted with status
	// "revoked" below.
	//
	// "Ran" is the union of TWO populations (spec AD-3): `task_usage` targets
	// (cost/token-bearing runs) and the agent_task_queue targets from
	// `usageRows` (every run, including failed ones that never produced a
	// usage row). Reading only the former made a target that only ever had
	// failed runs vanish the moment its share was revoked, even though its
	// `calls` count lives in the queue aggregate.
	shareByWorkspace := make(map[string]db.AgentWorkspaceShare, len(shares))
	wsIDs := make([]pgtype.UUID, 0, len(shares)+len(costRows)+len(usageRows))
	for _, share := range shares {
		shareByWorkspace[util.UUIDToString(share.WorkspaceID)] = share
		wsIDs = append(wsIDs, share.WorkspaceID)
	}
	revokedTargets := make([]string, 0, len(costRows)+len(usageRows))
	seenRevoked := make(map[string]struct{}, len(costRows)+len(usageRows))
	// A global agent reaches every workspace without a share row, so a
	// cross-workspace run is normal use rather than a revocation. Only live
	// shares are listed for it (spec boundary "全局智能体": no revoked label).
	if !agent.IsGlobal {
		publisherWS := util.UUIDToString(agent.WorkspaceID)
		addRevokedTarget := func(wsID string) {
			if wsID == "" || wsID == publisherWS {
				// The publisher's own runs are self-use, never a target
				// workspace (COST-3): the usage aggregate also carries them,
				// so this exclusion cannot be inherited from the SQL filter.
				return
			}
			if _, live := shareByWorkspace[wsID]; live {
				return
			}
			if _, dup := seenRevoked[wsID]; dup {
				return
			}
			parsed, err := util.ParseUUID(wsID)
			if err != nil {
				return
			}
			seenRevoked[wsID] = struct{}{}
			revokedTargets = append(revokedTargets, wsID)
			wsIDs = append(wsIDs, parsed)
		}
		for _, row := range costRows {
			addRevokedTarget(util.UUIDToString(row.TargetWorkspaceID))
		}
		for _, row := range usageRows {
			addRevokedTarget(util.UUIDToString(row.ContextWorkspaceID))
		}
		// Deterministic order: costRows come ordered from SQL, usageRows do
		// not, and a summary whose row order drifts between requests reads as
		// a change to the client.
		sort.Strings(revokedTargets)
	}
	wsNames := map[string]string{}
	if len(wsIDs) > 0 {
		if wss, err := a.Q.GetWorkspacesByIDs(ctx, wsIDs); err == nil {
			for _, ws := range wss {
				wsNames[util.UUIDToString(ws.ID)] = ws.Name
			}
		} else {
			slog.WarnContext(ctx, "share usage: load workspace names failed", "error", err)
		}
	}

	entries := make([]shareUsageEntry, 0, len(shares)+len(revokedTargets))
	for _, share := range shares {
		wsID := util.UUIDToString(share.WorkspaceID)
		usage := usageOf(usageIndex, util.UUIDToString(agent.ID), wsID)
		entries = append(entries, shareUsageEntry{
			WorkspaceID:       wsID,
			WorkspaceName:     wsNames[wsID],
			Status:            share.Status,
			Calls:             usage.Calls,
			LastUsedAt:        usage.LastUsedAt,
			LastFailureAt:     usage.LastFailureAt,
			LastFailureReason: usage.LastFailureReason,
			shareUsageCost:    shareUsageCostOf(costIndex, wsID, isPublisherAdmin),
		})
	}
	// A target workspace that is gone yields no workspace name and no issue/chat
	// rows either, so its runs resolve to no target at all; an empty name here
	// is the defensive case, never a fabricated snapshot (COST-10).
	for _, wsID := range revokedTargets {
		usage := usageOf(usageIndex, util.UUIDToString(agent.ID), wsID)
		entries = append(entries, shareUsageEntry{
			WorkspaceID:       wsID,
			WorkspaceName:     wsNames[wsID],
			Status:            shareStatusRevoked,
			Calls:             usage.Calls,
			LastUsedAt:        usage.LastUsedAt,
			LastFailureAt:     usage.LastFailureAt,
			LastFailureReason: usage.LastFailureReason,
			shareUsageCost:    shareUsageCostOf(costIndex, wsID, isPublisherAdmin),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}
