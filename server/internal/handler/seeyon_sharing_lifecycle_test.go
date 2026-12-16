// 共享生命周期的回归测试（子需求 ②）。
// 覆盖 spec LC-1/LC-3（失效与归属呈现）、LC-4（收件人只含当前成员）、
// LC-5（归档/恢复通知）、LC-6（归档不可再分享）、LC-8（工作区删除清理）、
// LC-9（超管同一口径）。 by AI.Coding
package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// lifecycleEntry 是治理清单里与生命周期相关的字段。
type lifecycleEntry struct {
	AgentID    string `json:"agent_id"`
	Status     string `json:"status"`
	Archived   bool   `json:"archived"`
	SharerLeft bool   `json:"sharer_left"`
	SharedBy   any    `json:"shared_by"`
}

func governanceEntriesOf(t *testing.T, rec *httptest.ResponseRecorder) []lifecycleEntry {
	t.Helper()
	var entries []lifecycleEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		t.Fatalf("decode governance list: %v (%s)", err, rec.Body.String())
	}
	return entries
}

func findEntry(entries []lifecycleEntry, agentID string) *lifecycleEntry {
	for i := range entries {
		if entries[i].AgentID == agentID {
			return &entries[i]
		}
	}
	return nil
}

// LC-1 / LC-3：归档 → 失效可辨；分享人离开 → 只加标注、状态不变。
func TestGovernanceListLifecycleMarks(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedGovernanceFixture(t, "lifecycle-marks")

	// 1) 初始：生效、未归档、分享人仍在。
	entries := governanceEntriesOf(t, callGovernance(t, fx.recvWS, fx.recvOwner))
	entry := findEntry(entries, fx.agentID)
	if entry == nil {
		t.Fatalf("清单里没有这条共享")
	}
	if entry.Archived || entry.SharerLeft || entry.Status != sharing.StatusActive {
		t.Fatalf("初始状态错：%+v", entry)
	}

	// 2) 分享人被移出接收工作区：记录仍在、仍生效，只加「分享人已离开」标注。
	if _, err := testPool.Exec(ctx, `
		DELETE FROM member WHERE workspace_id = $1 AND user_id = $2
	`, fx.recvWS, fx.shareBy); err != nil {
		t.Fatalf("remove sharer membership: %v", err)
	}
	entries = governanceEntriesOf(t, callGovernance(t, fx.recvWS, fx.recvOwner))
	entry = findEntry(entries, fx.agentID)
	if entry == nil {
		t.Fatalf("分享人离开后记录不得消失（spec LC-2/LC-3）")
	}
	if !entry.SharerLeft {
		t.Fatalf("分享人离开后应标注 sharer_left：%+v", entry)
	}
	if entry.Status != sharing.StatusActive {
		t.Fatalf("分享人离开不改变记录状态，got %q", entry.Status)
	}

	// 3) 发布方归档该智能体：失效可辨，且与「分享人已离开」可同时成立。
	if _, err := testPool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, fx.agentID); err != nil {
		t.Fatalf("archive agent: %v", err)
	}
	entries = governanceEntriesOf(t, callGovernance(t, fx.recvWS, fx.recvOwner))
	entry = findEntry(entries, fx.agentID)
	if entry == nil || !entry.Archived || !entry.SharerLeft {
		t.Fatalf("归档后应同时标出 archived 与 sharer_left：%+v", entry)
	}
}

// LC-4：收件人只含当前成员——离开的分享人不再收到通知，发布方 owner/admin 仍收到。
func TestNotifierRecipientsExcludeDepartedSharer(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedNotifyFixture(t, "lifecycle-recipients")
	shareInto(t, fx, "lifecycle-recipients-src")

	notifier := sharing.NewNotifier(testHandler.Queries, nil)
	agent, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(fx.agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	notifier.ShareRemoved(ctx, agent, util.MustParseUUID(fx.recvWS), util.MustParseUUID(fx.sharerID), util.MustParseUUID(fx.srcOwnerID))
	if got := len(loadInbox(t, fx.srcWS, fx.sharerID, sharing.InboxTypeShareRemoved)); got != 1 {
		t.Fatalf("分享人在发布方工作区时应收到 1 条，got %d", got)
	}
	if got := len(loadInbox(t, fx.srcWS, fx.srcOwnerID, sharing.InboxTypeShareRemoved)); got != 1 {
		t.Fatalf("发布方 owner 应收到 1 条，got %d", got)
	}

	// 分享人被移出发布方工作区：后续通知不再写给他。
	if _, err := testPool.Exec(ctx, `
		DELETE FROM member WHERE workspace_id = $1 AND user_id = $2
	`, fx.srcWS, fx.sharerID); err != nil {
		t.Fatalf("remove publisher membership: %v", err)
	}
	notifier.ShareRemoved(ctx, agent, util.MustParseUUID(fx.recvWS), util.MustParseUUID(fx.sharerID), util.MustParseUUID(fx.srcOwnerID))
	sharerItems := loadInbox(t, fx.srcWS, fx.sharerID, sharing.InboxTypeShareRemoved)
	if len(sharerItems) != 1 {
		t.Fatalf("离开后不得再新建通知给他，got %d 条", len(sharerItems))
	}
	// 合并窗口会把"又发了一次"写进同一行的 count —— 只有 count 没变才证明真的没发给他。
	if count, _ := sharerItems[0].Details["count"].(float64); count != 1 {
		t.Fatalf("已离开的分享人不应再被计入收件人（count 应保持 1），got %v", sharerItems[0].Details["count"])
	}
	// 发布方 owner 仍收到：合并后一条，count 升到 2。
	ownerItems := loadInbox(t, fx.srcWS, fx.srcOwnerID, sharing.InboxTypeShareRemoved)
	if len(ownerItems) != 1 {
		t.Fatalf("发布方 owner 应合并为 1 条，got %d", len(ownerItems))
	}
	if count, _ := ownerItems[0].Details["count"].(float64); count != 2 {
		t.Fatalf("发布方 owner 应收到第二次通知（count 2），got %v", ownerItems[0].Details["count"])
	}
}

// LC-5：归档/恢复各通知一次；合并；已拒绝的共享不打扰。
func TestAgentStateNotification(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedNotifyFixture(t, "lifecycle-state")
	shareInto(t, fx, "lifecycle-state-src")

	// 一条已拒绝的共享：不该收到归档通知。
	extraWS, extraOwnerID := seedWorkspace(t, "lifecycle-state-rejected")
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'rejected')
	`, fx.agentID, extraWS, fx.sharerID); err != nil {
		t.Fatalf("seed rejected share: %v", err)
	}

	archive := func() {
		t.Helper()
		req := withURLParam(newRequestAs(fx.sharerID, http.MethodPost, "/api/agents/"+fx.agentID+"/archive", nil), "id", fx.agentID)
		req.Header.Set("X-Workspace-Slug", "lifecycle-state-src")
		testutil.Call(t, testHandler.ArchiveAgent, req).Want(http.StatusOK)
	}
	restore := func() {
		t.Helper()
		req := withURLParam(newRequestAs(fx.sharerID, http.MethodPost, "/api/agents/"+fx.agentID+"/restore", nil), "id", fx.agentID)
		req.Header.Set("X-Workspace-Slug", "lifecycle-state-src")
		testutil.Call(t, testHandler.RestoreAgent, req).Want(http.StatusOK)
	}

	archive()
	items := loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeAgentState)
	if len(items) != 1 {
		t.Fatalf("归档应给接收方 owner 发 1 条，got %d", len(items))
	}
	if state, _ := items[0].Details["state"].(string); state != "archived" {
		t.Fatalf("details.state 应为 archived，got %v", items[0].Details)
	}
	if !strings.Contains(items[0].Title, "归档") {
		t.Fatalf("归档通知标题应说明归档：%q", items[0].Title)
	}
	// 已拒绝的共享不打扰。
	if got := len(loadInbox(t, extraWS, extraOwnerID, sharing.InboxTypeAgentState)); got != 0 {
		t.Fatalf("已拒绝的共享不应收到归档通知，got %d", got)
	}

	restore()
	items = loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeAgentState)
	if len(items) != 1 {
		t.Fatalf("恢复应与归档合并为同一条，got %d", len(items))
	}
	if state, _ := items[0].Details["state"].(string); state != "restored" {
		t.Fatalf("合并后应反映最新状态 restored，got %v", items[0].Details)
	}
	if count, _ := items[0].Details["count"].(float64); count != 2 {
		t.Fatalf("合并次数应为 2，got %v", items[0].Details["count"])
	}

	// 重复归档/恢复不应该绕过合并产生新行。
	archive()
	restore()
	if got := len(loadInbox(t, fx.recvWS, fx.recvOwnerID, sharing.InboxTypeAgentState)); got != 1 {
		t.Fatalf("重复归档/恢复仍应合并为 1 条，got %d", got)
	}
}

// LC-6：已归档的智能体不可再分享；非成员仍然先吃 403（不能用 409 探测）。
func TestShareArchivedAgentRefused(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedNotifyFixture(t, "lifecycle-archived-share")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, fx.agentID); err != nil {
		t.Fatalf("archive agent: %v", err)
	}

	req := newRequestAs(fx.sharerID, http.MethodPost, "/api/agents/"+fx.agentID+"/shares",
		map[string]any{"workspace_id": fx.recvWS})
	req.Header.Set("X-Workspace-Slug", "lifecycle-archived-share-src")
	rec := httptest.NewRecorder()
	testHandler.CreateAgentShare(rec, withURLParam(req, "id", fx.agentID))
	if rec.Code != http.StatusConflict {
		t.Fatalf("分享已归档的智能体应 409，got %d %s", rec.Code, rec.Body.String())
	}
	var rows int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM agent_workspace_share WHERE agent_id = $1
	`, fx.agentID).Scan(&rows); err != nil {
		t.Fatalf("count shares: %v", err)
	}
	if rows != 0 {
		t.Fatalf("被拒的分享不得留下记录，got %d", rows)
	}

	// 非目标工作区成员仍先吃 403（不能被 409 用来探测归档状态）。
	outsider := insertTestUser(t, "lifecycle-outsider@multica.test")
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')
	`, fx.srcWS, outsider); err != nil {
		t.Fatalf("add outsider: %v", err)
	}
	req = newRequestAs(outsider, http.MethodPost, "/api/agents/"+fx.agentID+"/shares",
		map[string]any{"workspace_id": fx.recvWS})
	req.Header.Set("X-Workspace-Slug", "lifecycle-archived-share-src")
	rec = httptest.NewRecorder()
	testHandler.CreateAgentShare(rec, withURLParam(req, "id", fx.agentID))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("非目标工作区成员应 403，got %d %s", rec.Code, rec.Body.String())
	}
}

// LC-8：工作区删除时双向清理共享记录，不留孤儿。
func TestSharingRecordsClearedWithWorkspace(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedGovernanceFixture(t, "lifecycle-cleanup")
	// 真正的反向共享：接收方工作区自己的智能体共享**出去**到发布方工作区。
	// 删除接收方工作区时这一半也要被清掉（S-17 的双向语义）。
	recvAgentID := dbfx.Agent(t, "lifecycle-cleanup-recv-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    fx.recvWS,
		"owner_id":        util.UUIDToString(fx.recvOwner.UserID),
		"permission_mode": "public_to",
	})
	var reverseShareID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
		RETURNING id
	`, recvAgentID, fx.srcWS, util.UUIDToString(fx.recvOwner.UserID)).Scan(&reverseShareID); err != nil {
		t.Fatalf("seed reverse share: %v", err)
	}

	// 走真实的删除入口（工作区删除事务），而不是直接调查询。
	req := withURLParam(newRequestAs(util.UUIDToString(fx.recvOwner.UserID), http.MethodDelete,
		"/api/workspaces/"+fx.recvWS, nil), "id", fx.recvWS)
	w := httptest.NewRecorder()
	testHandler.DeleteWorkspace(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("删除工作区应 204，got %d %s", w.Code, w.Body.String())
	}
	// 断言必须按**已知的共享行 id** 判定：工作区删除后它的 agent 行也消失了，
	// "agent_id IN (SELECT ... WHERE workspace_id = 已删工作区)" 会退化成空集，
	// 那种计数即使漏清发布出去的那一半也照样是 0（上一轮审查实测到的假绿）。
	var reverseLeft, receivedLeft int
	if err := testPool.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE id = $1),
			count(*) FILTER (WHERE workspace_id = $2)
		FROM agent_workspace_share
	`, reverseShareID, fx.recvWS).Scan(&reverseLeft, &receivedLeft); err != nil {
		t.Fatalf("count leftovers: %v", err)
	}
	if reverseLeft != 0 {
		t.Fatalf("工作区删除后，发布出去的那条共享必须一并清理（id=%s）", reverseShareID)
	}
	if receivedLeft != 0 {
		t.Fatalf("工作区删除后，收到的那条共享必须清理，剩 %d 条", receivedLeft)
	}
}

// LC-9：超管经中间件合成 owner 成员后能读任一工作区的治理清单，失效行不被隐去。
func TestGovernanceListForSuperAdminKeepsInvalidRows(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := seedGovernanceFixture(t, "lifecycle-superadmin")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, fx.agentID); err != nil {
		t.Fatalf("archive agent: %v", err)
	}
	// 中间件对超管的处理就是合成一个 owner 成员行（middleware/workspace.go）：
	// 这里直接用该工作区 owner 的成员行模拟合成结果，验证"超管读得到且失效行不隐去"。
	superAdmin := fx.recvOwner
	superAdmin.Role = "owner"

	entries := governanceEntriesOf(t, callGovernance(t, fx.recvWS, superAdmin))
	entry := findEntry(entries, fx.agentID)
	if entry == nil {
		t.Fatalf("超管读清单时失效行不得被隐去")
	}
	if !entry.Archived {
		t.Fatalf("超管看到的失效原因应与其他治理角色一致：%+v", entry)
	}

	// 普通成员仍然拿不到清单。
	plain := loadMemberRow(t, fx.recvWS, testUserID)
	if rec := callGovernance(t, fx.recvWS, plain); rec.Code != http.StatusForbidden {
		t.Fatalf("普通成员读清单应 403，got %d", rec.Code)
	}
}
