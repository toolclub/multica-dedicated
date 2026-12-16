// 治理清单 / 发布方摘要 / 成员侧状态投影的回归测试（T4 剩余部分）。
// 覆盖 spec FR6/FR7/FR8/FR14/FR15 与 AC5/AC6/AC7/AC10。 by AI.Coding
package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// governanceFixture 造一条"发布方工作区 → 接收方工作区"的完整共享：
// 智能体引用一个个人变量、有一次成功调用与一次失败调用、一个成员已配好该变量。
type governanceFixture struct {
	recvWS    string
	recvOwner db.Member
	srcWS     string
	srcOwner  string
	agentID   string
	shareBy   string // 分享人（接收方普通成员）
}

func seedGovernanceFixture(t *testing.T, slug string) governanceFixture {
	t.Helper()
	ctx := context.Background()

	recvWS, recvOwnerID := seedWorkspace(t, slug)
	srcWS, srcOwner := seedWorkspace(t, slug+"-src")

	// 分享人是接收方成员（同时是发布方成员，按 CreateAgentShare 的准入要求）。
	sharerID := insertTestUser(t, slug+"-sharer@multica.test")
	for _, ws := range []string{recvWS, srcWS} {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')
		`, ws, sharerID); err != nil {
			t.Fatalf("add sharer membership: %v", err)
		}
	}

	agentID := dbfx.Agent(t, slug+"-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"owner_id":        srcOwner,
		"permission_mode": "public_to",
		"instructions":    "使用 $OPS_TOKEN 访问运维平台。",
		"mcp_config": testutil.Raw(`'{"mcpServers":{"ops":{"url":"https://ops.example.com/api/v1/mcp/?token=$OPS_TOKEN",
			"headers":{"Authorization":"Bearer $OPS_TOKEN"}}}}'::jsonb`),
	})
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, agentID, recvWS, sharerID); err != nil {
		t.Fatalf("seed share: %v", err)
	}

	// 用量：两次调用都发生在接收方工作区（chat 会话上下文），其中一次失败。
	var chatID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, status)
		VALUES ($1, $2, $3, 'gov usage', 'active') RETURNING id
	`, recvWS, agentID, sharerID).Scan(&chatID); err != nil {
		t.Fatalf("insert chat session: %v", err)
	}
	for i, failure := range []any{nil, "agent_error.provider_network"} {
		createdAt := "now() - interval '" + string(rune('0'+2-i)) + " hours'"
		if _, err := testPool.Exec(ctx, `
			INSERT INTO agent_task_queue (agent_id, chat_session_id, runtime_id, status, completed_at, created_at, failure_reason)
			VALUES ($1, $2, $3, 'completed', now(), `+createdAt+`, $4)
		`, agentID, chatID, testRuntimeID, failure); err != nil {
			t.Fatalf("insert task usage: %v", err)
		}
	}

	// 变量面：分享人（接收方成员）配好了这个变量。
	if _, err := testPool.Exec(ctx, `
		INSERT INTO user_variable (user_id, name, ciphertext, hint, created_by)
		VALUES ($1, 'OPS_TOKEN', '\x00'::bytea, 'test', $1)
	`, sharerID); err != nil {
		t.Fatalf("insert user variable: %v", err)
	}

	return governanceFixture{
		recvWS:    recvWS,
		recvOwner: loadMemberRow(t, recvWS, recvOwnerID),
		srcWS:     srcWS,
		srcOwner:  srcOwner,
		agentID:   agentID,
		shareBy:   sharerID,
	}
}

type governanceEntryJSON struct {
	AgentID             string `json:"agent_id"`
	Name                string `json:"name"`
	IsBuiltin           bool   `json:"is_builtin"`
	SourceWorkspaceID   string `json:"source_workspace_id"`
	SourceWorkspaceName string `json:"source_workspace_name"`
	SharedBy            string `json:"shared_by"`
	SharedByName        string `json:"shared_by_name"`
	Status              string `json:"status"`
	DecidedBy           any    `json:"decided_by"`
	DecidedAt           any    `json:"decided_at"`
	Usage               struct {
		Calls             int `json:"calls"`
		LastUsedAt        any `json:"last_used_at"`
		LastFailureAt     any `json:"last_failure_at"`
		LastFailureReason any `json:"last_failure_reason"`
	} `json:"usage"`
	RequiredVariables       []string `json:"required_variables"`
	ConfiguredVariableUsers int32    `json:"configured_variable_users"`
	Archived                bool     `json:"archived"`
	CredentialSurface       []struct {
		Address    string   `json:"address"`
		Injection  string   `json:"injection"`
		Names      []string `json:"names"`
		Deployment bool     `json:"deployment"`
	} `json:"credential_surface"`
}

// callGovernance 直接调治理清单处理器（路由已由 cmd/server 的路由可达性测试覆盖）。
func callGovernance(t *testing.T, wsID string, m db.Member) *httptest.ResponseRecorder {
	t.Helper()
	api := &sharing.API{Q: testHandler.Queries}
	req := httptest.NewRequest(http.MethodGet, "/api/agents/foreign", nil)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), wsID, m))
	rec := httptest.NewRecorder()
	api.ListGovernance(rec, req)
	return rec
}

func TestGovernanceListEndpoint(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedGovernanceFixture(t, "gov-list")

	// 非 owner/admin 拿不到清单（用量与凭据接触面只给治理角色）。
	plain := loadMemberRow(t, fx.recvWS, testUserID)
	if rec := callGovernance(t, fx.recvWS, plain); rec.Code != http.StatusForbidden {
		t.Fatalf("普通成员读治理清单应 403，got %d %s", rec.Code, rec.Body.String())
	}

	rec := callGovernance(t, fx.recvWS, fx.recvOwner)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner 读治理清单应 200，got %d %s", rec.Code, rec.Body.String())
	}
	var entries []governanceEntryJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	var entry *governanceEntryJSON
	for i := range entries {
		if entries[i].AgentID == fx.agentID {
			entry = &entries[i]
		}
	}
	if entry == nil {
		t.Fatalf("清单里没有这条外来智能体：%s", rec.Body.String())
	}
	if entry.Name == "" || entry.SourceWorkspaceName == "" {
		t.Fatalf("来源信息缺失：%+v", entry)
	}
	if entry.SourceWorkspaceID != fx.srcWS {
		t.Fatalf("source_workspace_id = %q, want %q", entry.SourceWorkspaceID, fx.srcWS)
	}
	if entry.SharedBy != fx.shareBy || entry.SharedByName == "" {
		t.Fatalf("分享人信息缺失：shared_by=%q shared_by_name=%q", entry.SharedBy, entry.SharedByName)
	}
	if entry.Status != sharing.StatusActive {
		t.Fatalf("status = %q, want active", entry.Status)
	}
	if entry.Usage.Calls != 2 || entry.Usage.LastUsedAt == nil {
		t.Fatalf("用量聚合错：%+v", entry.Usage)
	}
	if entry.Usage.LastFailureReason != "agent_error.provider_network" {
		t.Fatalf("最近失败原因 = %v", entry.Usage.LastFailureReason)
	}
	if len(entry.RequiredVariables) != 1 || entry.RequiredVariables[0] != "OPS_TOKEN" {
		t.Fatalf("required_variables = %v", entry.RequiredVariables)
	}
	if entry.ConfiguredVariableUsers != 1 {
		t.Fatalf("configured_variable_users = %d, want 1", entry.ConfiguredVariableUsers)
	}
	// 凭据接触面：只给地址、注入位置与变量名；地址不带查询串，值一律不出现。
	if len(entry.CredentialSurface) == 0 {
		t.Fatalf("凭据接触面为空")
	}
	sawHeader := false
	for _, target := range entry.CredentialSurface {
		for _, name := range target.Names {
			if name != "OPS_TOKEN" {
				t.Fatalf("接触面出现意外变量名 %q", name)
			}
		}
		if target.Injection == "header Authorization" {
			sawHeader = true
			if target.Address == "" || target.Address[len(target.Address)-1] == '?' {
				t.Fatalf("地址应为主机+路径且去掉查询串，got %q", target.Address)
			}
		}
	}
	if !sawHeader {
		t.Fatalf("接触面缺少请求头注入位置：%+v", entry.CredentialSurface)
	}
	if body := rec.Body.String(); containsSubstring(body, "Bearer $OPS_TOKEN") || containsSubstring(body, "access_token") {
		t.Fatalf("响应里出现了配置值：%s", body)
	}
}

func containsSubstring(haystack, needle string) bool {
	return strings.Contains(haystack, needle)
}

type shareUsageJSON struct {
	Entries []struct {
		WorkspaceID       string `json:"workspace_id"`
		WorkspaceName     string `json:"workspace_name"`
		Status            string `json:"status"`
		Calls             int    `json:"calls"`
		LastUsedAt        any    `json:"last_used_at"`
		LastFailureAt     any    `json:"last_failure_at"`
		LastFailureReason any    `json:"last_failure_reason"`
	} `json:"entries"`
}

func TestShareUsageEndpoint(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedGovernanceFixture(t, "share-usage")

	api := &sharing.API{Q: testHandler.Queries}
	call := func(wsID string, m db.Member, agentID string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/agents/x/share-usage", nil)
		req = withURLParam(req, "agentId", agentID)
		req = req.WithContext(middleware.SetMemberContext(req.Context(), wsID, m))
		rec := httptest.NewRecorder()
		api.ShareUsage(rec, req)
		return rec
	}

	// 发布方工作区的普通成员看不到用量（spec FR14 / AC10）。
	publisherPlain := loadMemberRow(t, fx.srcWS, testUserID)
	if rec := call(fx.srcWS, publisherPlain, fx.agentID); rec.Code != http.StatusForbidden {
		t.Fatalf("发布方普通成员读用量应 403，got %d %s", rec.Code, rec.Body.String())
	}
	// 接收方 owner 也不是发布方：看不到。
	if rec := call(fx.recvWS, fx.recvOwner, fx.agentID); rec.Code != http.StatusForbidden {
		t.Fatalf("接收方 owner 读发布方用量应 403，got %d", rec.Code)
	}

	// 发布方 owner/admin 看得到，且只看到目标工作区的用量。
	publisherOwner := loadMemberRow(t, fx.srcWS, fx.srcOwner)
	rec := call(fx.srcWS, publisherOwner, fx.agentID)
	if rec.Code != http.StatusOK {
		t.Fatalf("发布方 owner 读用量应 200，got %d %s", rec.Code, rec.Body.String())
	}
	var usage shareUsageJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &usage); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(usage.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(usage.Entries))
	}
	entry := usage.Entries[0]
	if entry.WorkspaceID != fx.recvWS || entry.WorkspaceName == "" {
		t.Fatalf("目标工作区信息缺失：%+v", entry)
	}
	if entry.Calls != 2 || entry.LastUsedAt == nil || entry.LastFailureReason != "agent_error.provider_network" {
		t.Fatalf("用量摘要错：%+v", entry)
	}

	// 智能体 owner 也能看（他就是发布方成员）。
	ownerCall := call(fx.srcWS, loadMemberRow(t, fx.srcWS, fx.srcOwner), fx.agentID)
	if ownerCall.Code != http.StatusOK {
		t.Fatalf("智能体 owner 读用量应 200，got %d", ownerCall.Code)
	}
	// 不存在的智能体 → 404
	if rec := call(fx.srcWS, publisherOwner, "00000000-0000-0000-0000-000000000000"); rec.Code != http.StatusNotFound {
		t.Fatalf("未知智能体应 404，got %d", rec.Code)
	}
}

// listAgentFor 在指定工作区里读智能体列表（X-Workspace-Slug 决定工作区）。
func listAgentFor(t *testing.T, userID, slug, agentID string) *AgentResponse {
	t.Helper()
	req := newRequestAs(userID, "GET", "/api/agents", nil)
	req.Header.Set("X-Workspace-Slug", slug)
	var rows []AgentResponse
	testutil.Call(t, testHandler.ListAgents, req).Want(http.StatusOK).JSON(&rows)
	for i := range rows {
		if rows[i].ID == agentID {
			return &rows[i]
		}
	}
	return nil
}

func TestSharedAgentMemberProjection(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedGovernanceFixture(t, "member-projection")
	sharer := loadMemberRow(t, fx.recvWS, fx.shareBy)

	// 1) 分享人没配变量……他配了；用没配变量的接收方 owner 看：可行动原因 + 变量名。
	ownerView := listAgentFor(t, util.UUIDToString(fx.recvOwner.UserID), "member-projection", fx.agentID)
	if ownerView == nil {
		t.Fatalf("共享智能体不在接收方列表里")
	}
	if ownerView.ShareStatus != sharing.MemberStatusUnavailable ||
		ownerView.ShareReason != sharing.ReasonMissingVariables ||
		!ownerView.ShareActionable {
		t.Fatalf("缺变量投影错：%+v", ownerView.MemberProjection)
	}
	if len(ownerView.ShareReasonNames) != 1 || ownerView.ShareReasonNames[0] != "OPS_TOKEN" {
		t.Fatalf("应给出缺失变量名，got %v", ownerView.ShareReasonNames)
	}

	// 2) 分享人自己配好了变量 → 可用。
	sharerView := listAgentFor(t, fx.shareBy, "member-projection", fx.agentID)
	if sharerView == nil {
		t.Fatalf("分享人看不到共享智能体")
	}
	if sharerView.ShareStatus != sharing.MemberStatusAvailable || sharerView.ShareReason != "" {
		t.Fatalf("配好变量后应为 available，got %+v", sharerView.MemberProjection)
	}

	// 3) 接收方拒绝 → 已是本区拒绝态。
	if _, err := testPool.Exec(context.Background(), `
		UPDATE agent_workspace_share SET status = 'rejected' WHERE agent_id = $1 AND workspace_id = $2
	`, fx.agentID, fx.recvWS); err != nil {
		t.Fatalf("reject share: %v", err)
	}
	rejected := listAgentFor(t, fx.shareBy, "member-projection", fx.agentID)
	if rejected == nil || rejected.ShareStatus != sharing.MemberStatusRejected || rejected.ShareReason != sharing.ReasonShareRejected {
		t.Fatalf("拒绝后投影错：%+v", rejected)
	}

	// 4) 本区策略禁止 → 不可用且原因是策略（对成员可见、但不可自行解决）。
	if _, err := testPool.Exec(context.Background(), `
		UPDATE agent_workspace_share SET status = 'active' WHERE agent_id = $1 AND workspace_id = $2
	`, fx.agentID, fx.recvWS); err != nil {
		t.Fatalf("restore share: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		UPDATE workspace SET settings = '{"foreign_agent_policy":"deny"}'::jsonb WHERE id = $1
	`, fx.recvWS); err != nil {
		t.Fatalf("deny policy: %v", err)
	}
	denied := listAgentFor(t, fx.shareBy, "member-projection", fx.agentID)
	if denied == nil || denied.ShareStatus != sharing.MemberStatusUnavailable ||
		denied.ShareReason != sharing.ReasonPolicyDeny || denied.ShareActionable {
		t.Fatalf("策略禁止后投影错：%+v", denied)
	}

	// 5) 详情页与列表同一结论，并且 shared_by 有值（成员侧要显示来源）。
	var detail AgentResponse
	detailReq := withURLParam(newRequestAs(fx.shareBy, "GET", "/api/agents/"+fx.agentID, nil), "id", fx.agentID)
	detailReq.Header.Set("X-Workspace-Slug", "member-projection")
	testutil.Call(t, testHandler.GetAgent, detailReq).Want(http.StatusOK).JSON(&detail)
	if detail.ShareStatus != sharing.MemberStatusUnavailable || detail.ShareReason != sharing.ReasonPolicyDeny {
		t.Fatalf("详情页投影与列表不一致：%+v", detail.MemberProjection)
	}
	if detail.SharedBy != fx.shareBy {
		t.Fatalf("详情页 shared_by = %q, want %q", detail.SharedBy, fx.shareBy)
	}
	_ = sharer
}

// 内建共享只对分享人可见可用（spec FR6 / AC5），分享人离开接收工作区后记录消失。
func TestBuiltinShareVisibilityAndCleanup(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	recvWS, _ := seedWorkspace(t, "builtin-share-recv")
	srcWS, srcOwner := seedWorkspace(t, "builtin-share-src")

	sharerID := insertTestUser(t, "builtin-share-sharer@multica.test")
	for _, ws := range []string{recvWS, srcWS} {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')
		`, ws, sharerID); err != nil {
			t.Fatalf("add sharer membership: %v", err)
		}
	}
	otherMemberID := insertTestUser(t, "builtin-share-other@multica.test")
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')
	`, recvWS, otherMemberID); err != nil {
		t.Fatalf("add other member: %v", err)
	}

	agentID := dbfx.Agent(t, "builtin-share-mika", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"owner_id":        srcOwner,
		"system_key":      "mika",
		"permission_mode": "public_to",
	})
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by)
		VALUES ($1, $2, $3)
	`, agentID, recvWS, sharerID); err != nil {
		t.Fatalf("seed share: %v", err)
	}

	if got := listAgentFor(t, sharerID, "builtin-share-recv", agentID); got == nil {
		t.Fatalf("分享人应能看到自己带进来的内建智能体")
	}
	if got := listAgentFor(t, otherMemberID, "builtin-share-recv", agentID); got != nil {
		t.Fatalf("其他成员不得在列表里看到内建共享：%+v", got)
	}
	detailReq := withURLParam(newRequestAs(otherMemberID, "GET", "/api/agents/"+agentID, nil), "id", agentID)
	detailReq.Header.Set("X-Workspace-Slug", "builtin-share-recv")
	testutil.Call(t, testHandler.GetAgent, detailReq).Want(http.StatusForbidden)

	// 分享人离开接收工作区 → 内建共享记录随之清理（FR6）。
	revokeMemberForTest(t, recvWS, sharerID)
	var remaining int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2
	`, agentID, recvWS).Scan(&remaining); err != nil {
		t.Fatalf("count shares: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("分享人离开后内建共享记录应被清理，剩 %d 条", remaining)
	}
}

// revokeMemberForTest 走真实成员移除事务（DELETE FROM member 不会触发清理钩子）。
func revokeMemberForTest(t *testing.T, workspaceID, userID string) {
	t.Helper()
	member := loadMemberRow(t, workspaceID, userID)
	_, err := testHandler.revokeAndRemoveMember(
		context.Background(),
		member.WorkspaceID,
		member.UserID,
		member.ID,
		member.UserID,
	)
	if err != nil {
		t.Fatalf("revoke member: %v", err)
	}
}

// W3/FR9：用量里的"最近失败时间"要外发（不只是分类），成员侧不可用原因也要带
// 最近一次相关运行的时间。
func TestGovernanceUsageCarriesLastFailureAt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedGovernanceFixture(t, "usage-freshness")

	rec := callGovernance(t, fx.recvWS, fx.recvOwner)
	if rec.Code != http.StatusOK {
		t.Fatalf("治理清单应 200，got %d %s", rec.Code, rec.Body.String())
	}
	var entries []governanceEntryJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var entry *governanceEntryJSON
	for i := range entries {
		if entries[i].AgentID == fx.agentID {
			entry = &entries[i]
		}
	}
	if entry == nil {
		t.Fatalf("清单里没有这条外来智能体")
	}
	if entry.Usage.LastFailureAt == nil {
		t.Fatalf("用量应包含 last_failure_at（FR9 原因新鲜度）：%+v", entry.Usage)
	}

	// 发布方摘要同样带这个时间。
	api := &sharing.API{Q: testHandler.Queries}
	usageReq := httptest.NewRequest(http.MethodGet, "/api/agents/x/share-usage", nil)
	usageReq = withURLParam(usageReq, "agentId", fx.agentID)
	usageReq = usageReq.WithContext(middleware.SetMemberContext(usageReq.Context(), fx.srcWS, loadMemberRow(t, fx.srcWS, fx.srcOwner)))
	usageRec := httptest.NewRecorder()
	api.ShareUsage(usageRec, usageReq)
	if usageRec.Code != http.StatusOK {
		t.Fatalf("发布方摘要应 200，got %d %s", usageRec.Code, usageRec.Body.String())
	}
	var usage shareUsageJSON
	if err := json.Unmarshal(usageRec.Body.Bytes(), &usage); err != nil {
		t.Fatalf("decode usage: %v", err)
	}
	if len(usage.Entries) != 1 || usage.Entries[0].LastFailureAt == nil {
		t.Fatalf("发布方摘要应带 last_failure_at：%+v", usage.Entries)
	}
}

// W6：治理清单的凭据接触面与变量面要按"生效配置"算——绑定并启用的 workspace
// MCP server 在 claim 时会被合并进 mcp_config，清单里漏掉就是少报了凭据去向。
func TestGovernanceListIncludesBoundMcpServers(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedGovernanceFixture(t, "bound-mcp")

	var serverID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace_mcp_server (workspace_id, name, config, created_by)
		VALUES ($1, 'bound-ops', '{"url":"https://bound.example.com/mcp/","headers":{"Authorization":"Bearer $BOUND_TOKEN"}}'::jsonb, $2)
		RETURNING id
	`, fx.srcWS, fx.srcOwner).Scan(&serverID); err != nil {
		t.Fatalf("seed workspace mcp server: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_mcp_server (agent_id, server_id, enabled) VALUES ($1, $2, TRUE)
	`, fx.agentID, serverID); err != nil {
		t.Fatalf("bind mcp server: %v", err)
	}

	rec := callGovernance(t, fx.recvWS, fx.recvOwner)
	var entries []governanceEntryJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var entry *governanceEntryJSON
	for i := range entries {
		if entries[i].AgentID == fx.agentID {
			entry = &entries[i]
		}
	}
	if entry == nil {
		t.Fatalf("清单里没有这条外来智能体")
	}
	sawBound := false
	for _, target := range entry.CredentialSurface {
		for _, name := range target.Names {
			if name == "BOUND_TOKEN" {
				sawBound = true
			}
		}
	}
	if !sawBound {
		t.Fatalf("绑定的 server 引入的变量应出现在接触面里：%+v", entry.CredentialSurface)
	}
	foundRef := false
	for _, name := range entry.RequiredVariables {
		if name == "BOUND_TOKEN" {
			foundRef = true
		}
	}
	if !foundRef {
		t.Fatalf("绑定的 server 引入的变量应出现在变量面里：%v", entry.RequiredVariables)
	}

	// 停用绑定后，清单不再把它算进来。
	if _, err := testPool.Exec(ctx, `
		UPDATE agent_mcp_server SET enabled = FALSE WHERE agent_id = $1 AND server_id = $2
	`, fx.agentID, serverID); err != nil {
		t.Fatalf("disable binding: %v", err)
	}
	rec = callGovernance(t, fx.recvWS, fx.recvOwner)
	entries = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, e := range entries {
		for _, name := range e.RequiredVariables {
			if name == "BOUND_TOKEN" {
				t.Fatalf("停用的绑定不该出现在变量面里")
			}
		}
	}
}

// S7：共享指向的智能体被归档后，治理清单要能看出来（记录还在但跑不起来）。
func TestGovernanceListMarksArchivedAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedGovernanceFixture(t, "archived-share")
	if _, err := testPool.Exec(context.Background(), `
		UPDATE agent SET archived_at = now() WHERE id = $1
	`, fx.agentID); err != nil {
		t.Fatalf("archive agent: %v", err)
	}
	rec := callGovernance(t, fx.recvWS, fx.recvOwner)
	var entries []governanceEntryJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var archived bool
	for _, e := range entries {
		if e.AgentID == fx.agentID {
			archived = e.Archived
		}
	}
	if !archived {
		t.Fatalf("已归档的智能体应在清单里标出 archived：%s", rec.Body.String())
	}
}
