// 工作区策略端点的回归测试：默认允许、置禁止需确认（未确认只回预检不落库）、
// 非 owner/admin 被拒。覆盖 spec FR3 与 AC3。 by AI.Coding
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
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func loadMemberRow(t *testing.T, workspaceID, userID string) db.Member {
	t.Helper()
	var m db.Member
	if err := testPool.QueryRow(context.Background(), `
		SELECT id, workspace_id, user_id, role, created_at FROM member
		WHERE workspace_id = $1 AND user_id = $2
	`, workspaceID, userID).Scan(&m.ID, &m.WorkspaceID, &m.UserID, &m.Role, &m.CreatedAt); err != nil {
		t.Fatalf("load member %s/%s: %v", workspaceID, userID, err)
	}
	return m
}

func TestForeignAgentPolicyEndpoints(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID, ownerID := seedWorkspace(t, "foreign-agent-policy")
	owner := loadMemberRow(t, wsID, ownerID)
	plain := loadMemberRow(t, wsID, testUserID) // seedWorkspace 把 testUserID 加为 member

	// 造一个生效中的外来智能体：置为禁止时它必须出现在预检清单里，
	// 否则"未确认不落库"这条根本不会被触发（空工作区无需确认是正确语义）。
	srcWS, srcOwner := seedWorkspace(t, "foreign-agent-policy-src")
	affectedAgentID := dbfx.Agent(t, "policy-affected-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"permission_mode": "public_to",
		"owner_id":        srcOwner,
	})
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, affectedAgentID, wsID, testUserID); err != nil {
		t.Fatalf("seed active share: %v", err)
	}

	// 一条会把工作派给这个外来智能体的自动化：置为禁止后它不再产生新任务，
	// 因此必须出现在预检清单里（spec FR3 场景）。
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO autopilot (workspace_id, title, assignee_id, assignee_type, created_by_type, created_by_id)
		VALUES ($1, '巡检', $2, 'agent', 'member', $3)
	`, wsID, affectedAgentID, ownerID); err != nil {
		t.Fatalf("seed autopilot: %v", err)
	}

	api := &sharing.API{Q: testHandler.Queries, TX: testHandler.TxStarter}
	call := func(method, body string, m db.Member) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/foreign-agent-policy", strings.NewReader(body))
		req = req.WithContext(middleware.SetMemberContext(req.Context(), wsID, m))
		rec := httptest.NewRecorder()
		if method == http.MethodGet {
			api.GetPolicy(rec, req)
		} else {
			api.PutPolicy(rec, req)
		}
		return rec
	}
	policyOf := func(rec *httptest.ResponseRecorder) string {
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode policy body %q: %v", rec.Body.String(), err)
		}
		policy, _ := out["policy"].(string)
		return policy
	}

	// 1) 默认允许
	if rec := call(http.MethodGet, "", owner); rec.Code != http.StatusOK || policyOf(rec) != "allow" {
		t.Fatalf("默认策略应为 allow，got %d %s", rec.Code, rec.Body.String())
	}

	// 2) 非 owner/admin 被拒
	if rec := call(http.MethodGet, "", plain); rec.Code != http.StatusForbidden {
		t.Fatalf("普通成员访问策略应 403，got %d", rec.Code)
	}

	// 3) 置为禁止但未确认：不落库（仍是 allow），且返回预检清单
	rec := call(http.MethodPut, `{"policy":"deny"}`, owner)
	if rec.Code != http.StatusOK {
		t.Fatalf("未确认的禁止请求应 200 返回预检，got %d %s", rec.Code, rec.Body.String())
	}
	var preflight map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &preflight); err != nil {
		t.Fatalf("decode preflight: %v", err)
	}
	if applied, _ := preflight["applied"].(bool); applied {
		t.Fatalf("未确认时不应落库: %s", rec.Body.String())
	}
	list, ok := preflight["affected_agents"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("预检清单应列出 1 个将被停用的智能体: %s", rec.Body.String())
	}
	automations, ok := preflight["affected_automations"].([]any)
	if !ok || len(automations) != 1 {
		t.Fatalf("预检清单应列出 1 条依赖该智能体的自动化: %s", rec.Body.String())
	}
	first, _ := automations[0].(map[string]any)
	if kind, _ := first["kind"].(string); kind != "autopilot" {
		t.Fatalf("自动化类型 = %v, want autopilot", first["kind"])
	}
	if name, _ := first["name"].(string); name != "巡检" {
		t.Fatalf("自动化名称 = %v, want 巡检", first["name"])
	}
	if rec := call(http.MethodGet, "", owner); policyOf(rec) != "allow" {
		t.Fatalf("未确认的禁止请求不应改变策略，got %s", rec.Body.String())
	}

	// 4) 确认后落库
	rec = call(http.MethodPut, `{"policy":"deny","confirm":true}`, owner)
	if rec.Code != http.StatusOK {
		t.Fatalf("确认的禁止请求应 200，got %d %s", rec.Code, rec.Body.String())
	}
	var applied map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &applied)
	if v, _ := applied["applied"].(bool); !v {
		t.Fatalf("确认后应落库: %s", rec.Body.String())
	}
	if rec := call(http.MethodGet, "", owner); policyOf(rec) != "deny" {
		t.Fatalf("确认后策略应为 deny，got %s", rec.Body.String())
	}
}

// 目标工作区禁止外来智能体时，新的分享请求当场被拒并给出原因（spec FR3 / AC3）——
// 不是悄悄建一条永远跑不起来的共享。
func TestShareIntoTargetWithDeniedPolicyIsRefused(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	recvWS, _ := seedWorkspace(t, "policy-share-recv")
	srcWS, srcOwner := seedWorkspace(t, "policy-share-src")

	if _, err := testPool.Exec(ctx, `
		UPDATE workspace SET settings = '{"foreign_agent_policy":"deny"}'::jsonb WHERE id = $1
	`, recvWS); err != nil {
		t.Fatalf("deny policy: %v", err)
	}
	// 分享人是发布方的 owner，也是接收方成员：权限齐备，唯一拦路的是策略。
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')
		ON CONFLICT DO NOTHING
	`, recvWS, srcOwner); err != nil {
		t.Fatalf("add sharer membership: %v", err)
	}
	agentID := dbfx.Agent(t, "policy-share-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"permission_mode": "public_to",
	})

	req := newRequestAs(srcOwner, http.MethodPost, "/api/agents/"+agentID+"/shares",
		map[string]any{"workspace_id": recvWS})
	req.Header.Set("X-Workspace-Slug", "policy-share-src")
	rec := httptest.NewRecorder()
	testHandler.CreateAgentShare(rec, withURLParam(req, "id", agentID))
	if rec.Code != http.StatusConflict {
		t.Fatalf("策略禁止时分享应 409，got %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "does not accept shared agents") {
		t.Fatalf("拒绝原因应回给发布方：%s", rec.Body.String())
	}
	var rows int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2
	`, agentID, recvWS).Scan(&rows); err != nil {
		t.Fatalf("count shares: %v", err)
	}
	if rows != 0 {
		t.Fatalf("被拒的分享不得留下记录，got %d 行", rows)
	}
}
