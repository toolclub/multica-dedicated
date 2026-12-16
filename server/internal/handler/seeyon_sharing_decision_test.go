// 共享状态决策端点的回归测试：拒绝/解除的权限、路径工作区一致性、幂等与 404，
// 并验证它确实改变了调用闸门的结论（端点与准入是同一套事实）。 by AI.Coding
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

func TestSharedAgentShareDecisionEndpoint(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	srcWS, srcOwner := seedWorkspace(t, "share-decision-src")
	recvWS, recvOwnerID := seedWorkspace(t, "share-decision-recv")
	recvOwner := loadMemberRow(t, recvWS, recvOwnerID)
	plainMember := loadMemberRow(t, recvWS, testUserID)

	agentID := dbfx.Agent(t, "share-decision-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"permission_mode": "public_to",
		"owner_id":        srcOwner,
	})
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{
		"agent_id": agentID, "target_type": "workspace", "target_id": recvWS,
	})
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, agentID, recvWS, testUserID); err != nil {
		t.Fatalf("seed share: %v", err)
	}

	api := &sharing.API{Q: testHandler.Queries}
	decide := func(body, pathAgent, pathWS string, m db.Member, headerWS string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/api/agents/x/shares/y", strings.NewReader(body))
		req = withURLParam2(req, "agentId", pathAgent, "workspaceId", pathWS)
		req = req.WithContext(middleware.SetMemberContext(req.Context(), headerWS, m))
		rec := httptest.NewRecorder()
		api.DecideShare(rec, req)
		return rec
	}
	statusOf := func(rec *httptest.ResponseRecorder) string {
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %q: %v", rec.Body.String(), err)
		}
		s, _ := out["status"].(string)
		return s
	}
	agentRow, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	caller := loadMemberRow(t, recvWS, testUserID)

	// 1) 普通成员无权决策
	if rec := decide(`{"status":"rejected"}`, agentID, recvWS, plainMember, recvWS); rec.Code != http.StatusForbidden {
		t.Fatalf("普通成员决策应 403，got %d", rec.Code)
	}
	// 2) 路径工作区与调用工作区不一致时拒绝（防跨区误操作）
	if rec := decide(`{"status":"rejected"}`, agentID, srcWS, recvOwner, recvWS); rec.Code != http.StatusForbidden {
		t.Fatalf("工作区不一致应 403，got %d", rec.Code)
	}
	// 3) 拒绝生效：闸门随之拒绝调用
	if rec := decide(`{"status":"rejected"}`, agentID, recvWS, recvOwner, recvWS); rec.Code != http.StatusOK || statusOf(rec) != "rejected" {
		t.Fatalf("拒绝应 200 且状态为 rejected，got %d %s", rec.Code, rec.Body.String())
	}
	if testHandler.canInvokeAgent(ctx, agentRow, "member", util.UUIDToString(caller.UserID), util.UUIDToString(caller.UserID), recvWS) {
		t.Fatalf("已拒绝的共享不得再被调用")
	}
	// 4) 解除后恢复放行
	if rec := decide(`{"status":"active"}`, agentID, recvWS, recvOwner, recvWS); rec.Code != http.StatusOK || statusOf(rec) != "active" {
		t.Fatalf("解除应 200 且状态为 active，got %d %s", rec.Code, rec.Body.String())
	}
	if !testHandler.canInvokeAgent(ctx, agentRow, "member", util.UUIDToString(caller.UserID), util.UUIDToString(caller.UserID), recvWS) {
		t.Fatalf("解除后应恢复放行")
	}
	// 5) 不存在的共享记录 → 404
	otherAgent := dbfx.Agent(t, "share-decision-unshared", testRuntimeID, testutil.Cols{
		"workspace_id": srcWS, "permission_mode": "public_to", "owner_id": srcOwner,
	})
	if rec := decide(`{"status":"rejected"}`, otherAgent, recvWS, recvOwner, recvWS); rec.Code != http.StatusNotFound {
		t.Fatalf("无共享记录应 404，got %d %s", rec.Code, rec.Body.String())
	}
}

// 路径参数是客户端输入：畸形 UUID 必须是 400，而不是 MustParseUUID 的 panic→500。
// 契约声明的失败面只有 400/403/404。
func TestShareDecisionRejectsMalformedIDs(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	recvWS, recvOwnerID := seedWorkspace(t, "share-decision-badid")
	owner := loadMemberRow(t, recvWS, recvOwnerID)
	api := &sharing.API{Q: testHandler.Queries}

	call := func(agentID, workspaceID string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/agents/x/shares/y", strings.NewReader(`{"status":"rejected"}`))
		req = withURLParam2(req, "agentId", agentID, "workspaceId", workspaceID)
		req = req.WithContext(middleware.SetMemberContext(req.Context(), recvWS, owner))
		rec := httptest.NewRecorder()
		api.DecideShare(rec, req)
		return rec
	}

	if rec := call("not-a-uuid", recvWS); rec.Code != http.StatusBadRequest {
		t.Fatalf("畸形 agentId 应 400，got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("00000000-0000-0000-0000-000000000000", recvWS); rec.Code != http.StatusNotFound {
		t.Fatalf("合法但不存在应 404，got %d %s", rec.Code, rec.Body.String())
	}
}
