// 治理通知的回归测试：四类事件的收件人、凭据类不合并、其余 24 小时合并、
// 通知体不含接收方内容（spec FR10/FR11/FR12，AC9）。 by AI.Coding
package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type inboxRow struct {
	ID          string
	WorkspaceID string
	RecipientID string
	Type        string
	Severity    string
	Title       string
	Body        string
	Details     map[string]any
}

// loadInbox 读某个收件人在某个工作区里的某类通知。
func loadInbox(t *testing.T, workspaceID, recipientID, typ string) []inboxRow {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT id, workspace_id, recipient_id, type, severity, title, COALESCE(body, ''), COALESCE(details, '{}'::jsonb)
		FROM inbox_item
		WHERE workspace_id = $1 AND recipient_id = $2 AND type = $3
		ORDER BY created_at ASC
	`, workspaceID, recipientID, typ)
	if err != nil {
		t.Fatalf("load inbox items: %v", err)
	}
	defer rows.Close()
	out := []inboxRow{}
	for rows.Next() {
		var row inboxRow
		var details []byte
		if err := rows.Scan(&row.ID, &row.WorkspaceID, &row.RecipientID, &row.Type, &row.Severity, &row.Title, &row.Body, &details); err != nil {
			t.Fatalf("scan inbox item: %v", err)
		}
		_ = json.Unmarshal(details, &row.Details)
		out = append(out, row)
	}
	return out
}

// notifyFixture 造一条"分享人就是智能体 owner"的共享链路，返回各方 id。
type notifyFixture struct {
	recvWS      string
	recvOwnerID string
	srcWS       string
	srcOwnerID  string
	sharerID    string
	agentID     string
	recvWSName  string
	sharerName  string
}

func seedNotifyFixture(t *testing.T, slug string) notifyFixture {
	t.Helper()
	ctx := context.Background()
	recvWS, recvOwnerID := seedWorkspace(t, slug)
	srcWS, srcOwnerID := seedWorkspace(t, slug+"-src")

	sharerID := insertTestUser(t, slug+"-sharer@multica.test")
	for _, ws := range []string{recvWS, srcWS} {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')
		`, ws, sharerID); err != nil {
			t.Fatalf("add sharer membership: %v", err)
		}
	}
	// 分享人就是智能体 owner：canManageAgent 要求 owner 或工作区管理员。
	agentID := dbfx.Agent(t, slug+"-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"owner_id":        sharerID,
		"permission_mode": "public_to",
		"instructions":    "使用 $OPS_TOKEN 访问运维平台。",
	})
	var recvName, sharerName string
	if err := testPool.QueryRow(ctx, `SELECT name FROM workspace WHERE id = $1`, recvWS).Scan(&recvName); err != nil {
		t.Fatalf("load receiver name: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT name FROM "user" WHERE id = $1`, sharerID).Scan(&sharerName); err != nil {
		t.Fatalf("load sharer name: %v", err)
	}
	return notifyFixture{
		recvWS: recvWS, recvOwnerID: recvOwnerID,
		srcWS: srcWS, srcOwnerID: srcOwnerID,
		sharerID: sharerID, agentID: agentID,
		recvWSName: recvName, sharerName: sharerName,
	}
}

// shareInto 走真实分享端点，把智能体分享进接收方工作区。
func shareInto(t *testing.T, fx notifyFixture, slug string) {
	t.Helper()
	req := newRequestAs(fx.sharerID, http.MethodPost, "/api/agents/"+fx.agentID+"/shares",
		map[string]any{"workspace_id": fx.recvWS})
	req.Header.Set("X-Workspace-Slug", slug)
	testutil.Call(t, testHandler.CreateAgentShare, withURLParam(req, "id", fx.agentID)).Want(http.StatusCreated)
}

func TestGovernanceNotificationShareActivatedMergesWithinWindow(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedNotifyFixture(t, "notify-activate")

	shareInto(t, fx, "notify-activate-src")
	items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeShareActivated)
	if len(items) != 1 {
		t.Fatalf("接收方 owner 应收到 1 条新共享通知，got %d", len(items))
	}
	if items[0].Details["agent_id"] != fx.agentID {
		t.Fatalf("通知 details 缺少 agent_id：%+v", items[0].Details)
	}
	if items[0].Body == "" || !strings.Contains(items[0].Body, fx.sharerName) {
		t.Fatalf("通知正文应提到分享人：%q", items[0].Body)
	}

	// 再次分享（幂等）→ 24 小时内合并成一条，次数累加。
	shareInto(t, fx, "notify-activate-src")
	items = loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeShareActivated)
	if len(items) != 1 {
		t.Fatalf("24 小时内的同类事件应合并为一条，got %d", len(items))
	}
	if count, _ := items[0].Details["count"].(float64); count != 2 {
		t.Fatalf("合并次数 = %v, want 2", items[0].Details["count"])
	}
}

func TestGovernanceNotificationShareRemovedReachesPublisher(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedNotifyFixture(t, "notify-remove")
	shareInto(t, fx, "notify-remove-src")

	// 接收方 owner 拒绝：发布方（分享人 + 发布方 owner/admin）各收一条。
	api := &sharing.API{Q: testHandler.Queries, TX: testHandler.TxStarter}
	recvOwner := loadMemberRow(t, fx.recvWS, fx.recvOwnerID)
	req := httptest.NewRequest(http.MethodPatch, "/api/agents/x/shares/y", strings.NewReader(`{"status":"rejected"}`))
	req = withURLParam2(req, "agentId", fx.agentID, "workspaceId", fx.recvWS)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), fx.recvWS, recvOwner))
	rec := httptest.NewRecorder()
	api.DecideShare(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("拒绝应 200，got %d %s", rec.Code, rec.Body.String())
	}

	for _, recipient := range []struct {
		name string
		id   string
	}{
		{"发布方 owner", fx.srcOwnerID},
		{"分享人", fx.sharerID},
	} {
		// 收件箱落在发布方工作区（收件人在那里）。
		items := loadInbox(t, fx.srcWS, recipient.id, sharing.InboxTypeShareRemoved)
		if len(items) != 1 {
			t.Fatalf("%s 应收到 1 条共享失效通知，got %d", recipient.name, len(items))
		}
		// 通知体不得出现接收方的调用者身份（spec FR12）。
		if body := items[0].Body; strings.Contains(body, util.UUIDToString(recvOwner.UserID)) {
			t.Fatalf("通知体泄露了接收方的调用者：%q", body)
		}
	}

	// 接收方自己不该收到"共享失效"通知——那是发布方的事。
	if items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeShareRemoved); len(items) != 0 {
		t.Fatalf("接收方不应收到共享失效通知，got %d", len(items))
	}
}

// 发布方改配置：凭据接触面类立即单发且不合并，其余归入合并的一类。
func TestGovernanceNotificationCredentialChangeIsImmediate(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedNotifyFixture(t, "notify-surface")
	shareInto(t, fx, "notify-surface-src")

	ctx := context.Background()
	before, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(fx.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	notifier := sharing.NewNotifier(testHandler.Queries, nil)
	actor := parseUUID(fx.sharerID)

	// 1) 改注入位置（同一个变量多注入一个请求头）→ 接触面变更，立即单发。
	after := before
	after.McpConfig = []byte(`{"mcpServers":{"ops":{"url":"https://ops.example.com/api/v1/mcp/","headers":{"Authorization":"Bearer $OPS_TOKEN","X-Tenant":"$OPS_TOKEN"}}}}`)
	notifier.SharedAgentChanged(ctx, settingsForSharingTest(t, before), settingsForSharingTest(t, after), actor)

	surfaceItems := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeCredentialChanged)
	if len(surfaceItems) != 1 {
		t.Fatalf("接触面变更应立即单发 1 条，got %d", len(surfaceItems))
	}
	if immediate, _ := surfaceItems[0].Details["immediate"].(bool); !immediate {
		t.Fatalf("接触面变更必须标记为不合并：%+v", surfaceItems[0].Details)
	}
	if mergeable, _ := surfaceItems[0].Details["mergeable"].(bool); mergeable {
		t.Fatalf("接触面变更不得参与合并：%+v", surfaceItems[0].Details)
	}
	// 同一次改动不该再产生一条可合并的定义变更（否则同一次编辑打扰两遍）。
	if items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeDefinitionChanged); len(items) != 0 {
		t.Fatalf("纯接触面变更不应另发定义变更通知，got %d", len(items))
	}

	// 第二次同样的接触面变更：仍然单发（不并入上一条）。
	notifier.SharedAgentChanged(ctx, settingsForSharingTest(t, before), settingsForSharingTest(t, after), actor)
	if items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeCredentialChanged); len(items) != 2 {
		t.Fatalf("接触面变更不得合并，应累计 2 条，got %d", len(items))
	}

	// 2) 改指令 → 归入可合并的定义变更，并落在凭据之外。
	withNewInstructions := before
	withNewInstructions.Instructions = "换一套指令"
	notifier.SharedAgentChanged(ctx, settingsForSharingTest(t, before), settingsForSharingTest(t, withNewInstructions), actor)
	defItems := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeDefinitionChanged)
	if len(defItems) != 1 {
		t.Fatalf("指令变更应发 1 条定义变更，got %d", len(defItems))
	}
	if body := defItems[0].Body; !strings.Contains(body, sharing.KindInstructions) {
		t.Fatalf("定义变更正文应说明改了什么：%q", body)
	}

	// 3) 只改名字：不打扰。
	renamed := before
	renamed.Name = "ops-platform-2"
	notifier.SharedAgentChanged(ctx, settingsForSharingTest(t, before), settingsForSharingTest(t, renamed), actor)
	if items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeDefinitionChanged); len(items) != 1 {
		t.Fatalf("只改展示字段不该新增通知，got %d", len(items))
	}
}

// 发布方自己撤销共享（DELETE /shares/{workspaceID}）不产生"共享失效"通知。
func TestGovernanceNotificationPublisherRevokeIsSilent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedNotifyFixture(t, "notify-revoke")
	shareInto(t, fx, "notify-revoke-src")

	// 发布方撤销端点。
	delReq := newRequestAs(fx.sharerID, http.MethodDelete, "/api/agents/"+fx.agentID+"/shares/"+fx.recvWS, nil)
	delReq.Header.Set("X-Workspace-Slug", "notify-revoke-src")
	testutil.Call(t, testHandler.DeleteAgentShare, withURLParam2(delReq, "id", fx.agentID, "workspaceID", fx.recvWS)).
		Want(http.StatusOK)

	if items := loadInbox(t, fx.srcWS, fx.sharerID, sharing.InboxTypeShareRemoved); len(items) != 0 {
		t.Fatalf("发布方自己的撤销不该通知自己，got %d", len(items))
	}
}

// 契约 3 的撤销端点对两侧都开放（spec R2 双向撤销）：接收方 owner/admin 也能移除，
// 并因此通知发布方；发布方自己撤销保持安静。
func TestAgentShareRevokeIsBidirectionalAndNotifiesPublisher(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedNotifyFixture(t, "notify-bidir")
	shareInto(t, fx, "notify-bidir-src")

	// 接收方普通成员不能撤销。
	memberReq := newRequestAs(testUserID, http.MethodDelete, "/api/agents/"+fx.agentID+"/shares/"+fx.recvWS, nil)
	memberReq.Header.Set("X-Workspace-Slug", "notify-bidir")
	testutil.Call(t, testHandler.DeleteAgentShare,
		withURLParam2(memberReq, "id", fx.agentID, "workspaceID", fx.recvWS)).
		Want(http.StatusForbidden)

	// 接收方 owner 可以：路径里的工作区就是他治理的那个。
	ownerReq := newRequestAs(fx.recvOwnerID, http.MethodDelete, "/api/agents/"+fx.agentID+"/shares/"+fx.recvWS, nil)
	ownerReq.Header.Set("X-Workspace-Slug", "notify-bidir")
	testutil.Call(t, testHandler.DeleteAgentShare,
		withURLParam2(ownerReq, "id", fx.agentID, "workspaceID", fx.recvWS)).
		Want(http.StatusOK)

	var remaining int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2
	`, fx.agentID, fx.recvWS).Scan(&remaining); err != nil {
		t.Fatalf("count shares: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("接收方 owner 撤销后记录应消失，剩 %d 条", remaining)
	}
	// 幂等：发布方再删一次仍然 200（智能体在他的工作区里始终可寻址）。
	// 接收方做不到第二次——记录没了，这个智能体在接收方也不再可寻址（404），
	// 所以"幂等"这一条只在发布方一侧可验证。
	againReq := newRequestAs(fx.sharerID, http.MethodDelete, "/api/agents/"+fx.agentID+"/shares/"+fx.recvWS, nil)
	againReq.Header.Set("X-Workspace-Slug", "notify-bidir-src")
	testutil.Call(t, testHandler.DeleteAgentShare,
		withURLParam2(againReq, "id", fx.agentID, "workspaceID", fx.recvWS)).
		Want(http.StatusOK)

	// 发布方（分享人 + 发布方 owner）各收到一条共享失效通知；发布方自己再删
	// 一次不会再发（那是他自己的动作，不是接收方的移除）。
	for _, recipient := range []string{fx.sharerID, fx.srcOwnerID} {
		if items := loadInbox(t, fx.srcWS, recipient, sharing.InboxTypeShareRemoved); len(items) != 1 {
			t.Fatalf("发布方 %s 应收到 1 条共享失效通知，got %d", recipient, len(items))
		}
	}
}

// 发布方经 custom_env 端点改配置也要通知接收方（spec FR10/FR11）。
// custom_env 在 PATCH /api/agents/{id} 上是硬拒的，这里是唯一写路径：漏了它，
// "新增或修改变量引用 → 立即单发" 的承诺就落不到实处。
func TestGovernanceNotificationOnCustomEnvChange(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedNotifyFixture(t, "notify-env")
	shareInto(t, fx, "notify-env-src")

	// 新增一个"值里引用了变量"的环境变量：凭据去向多了一处（env API_BASE）。
	body := map[string]any{"custom_env": map[string]string{
		"API_BASE": "https://ops.example.com/$TENANT_ID",
	}}
	req := withURLParam(newRequestAs(fx.sharerID, http.MethodPut, "/api/agents/"+fx.agentID+"/env", body), "id", fx.agentID)
	req.Header.Set("X-Workspace-Slug", "notify-env-src")
	rec := httptest.NewRecorder()
	testHandler.UpdateAgentEnv(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("UpdateAgentEnv 应 200，got %d %s", rec.Code, rec.Body.String())
	}

	items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeCredentialChanged)
	if len(items) != 1 {
		t.Fatalf("改 custom_env 应给接收方 owner 发 1 条凭据接触面通知，got %d", len(items))
	}
	if immediate, _ := items[0].Details["immediate"].(bool); !immediate {
		t.Fatalf("接触面通知必须标为不合并：%+v", items[0].Details)
	}

	// 原样再存一次（没有实际变化）不应再发通知。
	req = withURLParam(newRequestAs(fx.sharerID, http.MethodPut, "/api/agents/"+fx.agentID+"/env", body), "id", fx.agentID)
	req.Header.Set("X-Workspace-Slug", "notify-env-src")
	rec = httptest.NewRecorder()
	testHandler.UpdateAgentEnv(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("重复保存应 200，got %d", rec.Code)
	}
	if items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeCredentialChanged); len(items) != 1 {
		t.Fatalf("没有实际变化时不该再发通知，got %d", len(items))
	}
}

// 给共享智能体绑定一个 workspace MCP server 同样改变凭据去向（claim 时它会被
// 合并进 mcp_config），接收方 owner 必须收到通知。
func TestGovernanceNotificationOnMcpBindingChange(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedNotifyFixture(t, "notify-mcp")
	shareInto(t, fx, "notify-mcp-src")

	var serverID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace_mcp_server (workspace_id, name, config, created_by)
		VALUES ($1, 'ops-mcp', '{"url":"https://ops.example.com/mcp/","headers":{"Authorization":"Bearer $OPS_TOKEN"}}'::jsonb, $2)
		RETURNING id
	`, fx.srcWS, fx.sharerID).Scan(&serverID); err != nil {
		t.Fatalf("seed workspace mcp server: %v", err)
	}

	req := withURLParam(newRequestAs(fx.sharerID, http.MethodPost, "/api/agents/"+fx.agentID+"/mcp-servers",
		map[string]any{"server_id": serverID}), "id", fx.agentID)
	req.Header.Set("X-Workspace-Slug", "notify-mcp-src")
	rec := httptest.NewRecorder()
	testHandler.AddAgentMcpServer(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("绑定 MCP server 应 200，got %d %s", rec.Code, rec.Body.String())
	}

	if items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeCredentialChanged); len(items) != 1 {
		t.Fatalf("绑定 MCP server 应发 1 条凭据接触面通知，got %d", len(items))
	}

	// 停用该绑定（凭据去向消失）：再发一条，仍不合并。
	toggle := withURLParam2(newRequestAs(fx.sharerID, http.MethodPut,
		"/api/agents/"+fx.agentID+"/mcp-servers/x/enabled", map[string]any{"enabled": false}),
		"id", fx.agentID, "serverId", serverID)
	toggle.Header.Set("X-Workspace-Slug", "notify-mcp-src")
	rec = httptest.NewRecorder()
	testHandler.SetAgentMcpServerEnabled(rec, toggle)
	if rec.Code != http.StatusOK {
		t.Fatalf("停用绑定应 200，got %d %s", rec.Code, rec.Body.String())
	}
	if items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeCredentialChanged); len(items) != 2 {
		t.Fatalf("停用绑定应再发 1 条（不合并），got %d", len(items))
	}
}

// 编辑/删除一个已被绑定的 workspace MCP server 同样改变各智能体的生效配置，
// 必须通知它们的共享接收方（复审第 2 轮发现：绑定/解绑有通知，改/删没有）。
func TestGovernanceNotificationOnBoundServerEditAndDelete(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedNotifyFixture(t, "notify-bound-srv")
	shareInto(t, fx, "notify-bound-srv-src")

	// 发布方的 owner 才能改 workspace 级 MCP server。
	srcOwner := loadMemberRow(t, fx.srcWS, fx.srcOwnerID)
	var serverID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace_mcp_server (workspace_id, name, config, created_by)
		VALUES ($1, 'bound-edit', '{"url":"https://one.example.com/mcp/","headers":{"Authorization":"Bearer $TOKEN_A"}}'::jsonb, $2)
		RETURNING id
	`, fx.srcWS, fx.srcOwnerID).Scan(&serverID); err != nil {
		t.Fatalf("seed workspace mcp server: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_mcp_server (agent_id, server_id, enabled) VALUES ($1, $2, TRUE)
	`, fx.agentID, serverID); err != nil {
		t.Fatalf("bind mcp server: %v", err)
	}
	// 绑定本身会发一条；从这里开始计基线。
	baseline := len(loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeCredentialChanged))

	// 1) 改地址 → 凭据去向变化 → 立即单发。
	updReq := withURLParam2(newRequestAs(fx.srcOwnerID, http.MethodPut,
		"/api/workspaces/x/mcp-servers/y", map[string]any{
			"config": map[string]any{
				"url":     "https://two.example.com/mcp/",
				"headers": map[string]any{"Authorization": "Bearer $TOKEN_B"},
			},
		}), "id", fx.srcWS, "serverId", serverID)
	updReq = updReq.WithContext(middleware.SetMemberContext(updReq.Context(), fx.srcWS, srcOwner))
	rec := httptest.NewRecorder()
	testHandler.UpdateWorkspaceMcpServer(rec, updReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("改 server 应 200，got %d %s", rec.Code, rec.Body.String())
	}
	if got := len(loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeCredentialChanged)); got != baseline+1 {
		t.Fatalf("改绑定的 server 应发 1 条凭据接触面通知，got baseline=%d now=%d", baseline, got)
	}

	// 2) 删 server（会级联删绑定）→ 凭据去向再变一次。
	delReq := withURLParam2(newRequestAs(fx.srcOwnerID, http.MethodDelete,
		"/api/workspaces/x/mcp-servers/y", nil), "id", fx.srcWS, "serverId", serverID)
	delReq = delReq.WithContext(middleware.SetMemberContext(delReq.Context(), fx.srcWS, srcOwner))
	rec = httptest.NewRecorder()
	testHandler.DeleteWorkspaceMcpServer(rec, delReq)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("删 server 应 204，got %d %s", rec.Code, rec.Body.String())
	}
	if got := len(loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeCredentialChanged)); got != baseline+2 {
		t.Fatalf("删绑定的 server 应再发 1 条，got baseline=%d now=%d", baseline, got)
	}
}

// 策略探测（S1）：非目标工作区成员先吃 403，拿不到"该工作区是否禁止外来智能体"。
func TestSharePolicyIsNotProbeableByNonMembers(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	recvWS, _ := seedWorkspace(t, "probe-policy-recv")
	srcWS, _ := seedWorkspace(t, "probe-policy-src")
	if _, err := testPool.Exec(ctx, `
		UPDATE workspace SET settings = '{"foreign_agent_policy":"deny"}'::jsonb WHERE id = $1
	`, recvWS); err != nil {
		t.Fatalf("deny policy: %v", err)
	}
	agentID := dbfx.Agent(t, "probe-policy-agent", testRuntimeID, testutil.Cols{
		"workspace_id": srcWS, "permission_mode": "public_to",
	})
	// 一个既不是接收方成员、也不是智能体 owner 的发布方成员。
	outsiderID := insertTestUser(t, "probe-policy-outsider@multica.test")
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')
	`, srcWS, outsiderID); err != nil {
		t.Fatalf("add outsider membership: %v", err)
	}

	req := newRequestAs(outsiderID, http.MethodPost, "/api/agents/"+agentID+"/shares",
		map[string]any{"workspace_id": recvWS})
	req.Header.Set("X-Workspace-Slug", "probe-policy-src")
	rec := httptest.NewRecorder()
	testHandler.CreateAgentShare(rec, withURLParam(req, "id", agentID))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("非目标工作区成员应 403（不能靠 409/403 探出对方策略），got %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "does not accept shared agents") {
		t.Fatalf("403 里不得泄露对方策略：%s", rec.Body.String())
	}
}

// 通知里的"分享人"取共享记录的 created_by（S2）：幂等再分享不改写它，用当前
// 操作者会把代分享的 admin 误报成分享人。
func TestShareActivatedNotificationNamesTheRecordedSharer(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedNotifyFixture(t, "notify-sharer")
	// 两个用户默认同名（都是 Test User），先给他们不同的显示名，断言才有意义。
	if _, err := testPool.Exec(ctx, `UPDATE "user" SET name = '原始分享人' WHERE id = $1`, fx.sharerID); err != nil {
		t.Fatalf("rename sharer: %v", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE "user" SET name = '代分享管理员' WHERE id = $1`, fx.srcOwnerID); err != nil {
		t.Fatalf("rename owner: %v", err)
	}
	fx.sharerName = "原始分享人"
	shareInto(t, fx, "notify-sharer-src")
	// 分享人之外，再让发布方 owner 成为接收方成员并代分享一次（幂等）。
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')
		ON CONFLICT DO NOTHING
	`, fx.recvWS, fx.srcOwnerID); err != nil {
		t.Fatalf("add publisher owner to receiver: %v", err)
	}
	req := newRequestAs(fx.srcOwnerID, http.MethodPost, "/api/agents/"+fx.agentID+"/shares",
		map[string]any{"workspace_id": fx.recvWS})
	req.Header.Set("X-Workspace-Slug", "notify-sharer-src")
	testutil.Call(t, testHandler.CreateAgentShare, withURLParam(req, "id", fx.agentID)).Want(http.StatusCreated)

	items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeShareActivated)
	if len(items) != 1 {
		t.Fatalf("合并后应只有 1 条，got %d", len(items))
	}
	if !strings.Contains(items[0].Body, fx.sharerName) {
		t.Fatalf("通知正文应点名原始分享人 %q：%q", fx.sharerName, items[0].Body)
	}
	if strings.Contains(items[0].Body, "代分享管理员") {
		t.Fatalf("通知正文不该把代分享的 admin 当成分享人：%q", items[0].Body)
	}
}

// 策略停用与"被移除"是两件事：文案必须区分（S3）。此时记录还在、重新分享会被 409。
func TestPolicyDenyNotificationSaysPausedNotRemoved(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	fx := seedNotifyFixture(t, "notify-policy")
	shareInto(t, fx, "notify-policy-src")

	api := &sharing.API{Q: testHandler.Queries, TX: testHandler.TxStarter}
	recvOwner := loadMemberRow(t, fx.recvWS, fx.recvOwnerID)
	req := httptest.NewRequest(http.MethodPut, "/api/foreign-agent-policy", strings.NewReader(`{"policy":"deny","confirm":true}`))
	req = req.WithContext(middleware.SetMemberContext(req.Context(), fx.recvWS, recvOwner))
	rec := httptest.NewRecorder()
	api.PutPolicy(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("确认禁止应 200，got %d %s", rec.Code, rec.Body.String())
	}

	items := loadInbox(t, fx.srcWS, fx.sharerID, sharing.InboxTypeShareRemoved)
	if len(items) != 1 {
		t.Fatalf("策略停用应通知发布方 1 条，got %d", len(items))
	}
	if !strings.Contains(items[0].Title, "暂停") {
		t.Fatalf("策略停用的标题应说明是暂停而不是移除：%q", items[0].Title)
	}
	if strings.Contains(items[0].Body, "你可以在智能体详情中重新分享") {
		t.Fatalf("策略停用时不该引导「重新分享」（会被 409 拒）：%q", items[0].Body)
	}
	if !strings.Contains(items[0].Body, "自动恢复") {
		t.Fatalf("策略停用应说明恢复后自动恢复：%q", items[0].Body)
	}
}

// S3：分享人账号已被删除时，正文不能留一个空名字（"来自 X 的  分享了…"）。
func TestShareActivatedNotificationSurvivesDeletedSharer(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedNotifyFixture(t, "notify-deleted-sharer")
	// 模拟"分享人账号已不存在"：共享行保留一个指向已消失用户的 created_by
	// （user 行有 agent_owner_id_fkey，真正删除拥有智能体的账号会被拒绝，所以这里
	// 用一个没有任何 user 行的 id —— 通知器查名字时拿到的就是空串）。
	missingSharer := util.MustParseUUID("00000000-0000-0000-0000-00000000abcd")
	agent, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(fx.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	sharing.NewNotifier(testHandler.Queries, nil).ShareActivated(
		ctx, agent, util.MustParseUUID(fx.recvWS), missingSharer, util.MustParseUUID(fx.srcOwnerID))

	items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeShareActivated)
	if len(items) != 1 {
		t.Fatalf("应写入 1 条通知，got %d", len(items))
	}
	if strings.Contains(items[0].Body, "来自") && strings.Contains(items[0].Body, " 的  分享") {
		t.Fatalf("分享人名缺失时不该留空洞：%q", items[0].Body)
	}
	if !strings.Contains(items[0].Body, "某成员") {
		t.Fatalf("正文应退回「某成员」：%q", items[0].Body)
	}
}

func settingsForSharingTest(t *testing.T, a db.Agent) agentsecret.Settings {
	t.Helper()
	settings, err := testHandler.AgentSecrets.Settings(a)
	if err != nil {
		t.Fatal(err)
	}
	return settings
}
