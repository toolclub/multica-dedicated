// 超管跨工作区治理读的集成测试（Seeyon 专属）。
//
// 为什么放在 cmd/server：超管的"可进入任一工作区"是**中间件**合成的 owner 成员行
// （middleware/workspace.go），handler 单测直接塞 member context 绕过了它——那样
// 验的只是"owner 能读"，不是"超管能读"（spec LC-9）。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func TestSuperAdminReadsForeignAgentGovernance(t *testing.T) {
	if testServer == nil || testPool == nil {
		t.Skip("no test server")
	}
	ctx := context.Background()

	var otherWS string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Super Admin Target', 'super-admin-target', '', 'SAT')
		RETURNING id
	`).Scan(&otherWS); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, otherWS)
	})

	// 目标工作区里的一条共享：分享人**不是**该工作区成员 → sharer_left=true；
	// 智能体已归档 → archived=true。用来断言超管看到的也是同一份数据。
	var agentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, visibility, permission_mode, max_concurrent_tasks, archived_at)
		VALUES ($1, 'super admin target agent', '', 'cloud', '{}'::jsonb, 'private', 'private', 1, now())
		RETURNING id
	`, otherWS).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}

	// 一个与目标工作区**没有成员关系**的超管。
	var adminID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO "user" (name, email, is_super_admin) VALUES ('Super Admin', 'super-admin@multica.test', TRUE)
		RETURNING id
	`).Scan(&adminID); err != nil {
		t.Fatalf("insert super admin: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, adminID)
	})
	// 分享人用超管的 id（他也不是成员）→ 这条共享天然 sharer_left=true。
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, agentID, otherWS, adminID); err != nil {
		t.Fatalf("seed share: %v", err)
	}

	token, err := generateTestJWT(adminID, "super-admin@multica.test", "Super Admin")
	if err != nil {
		t.Fatalf("generate jwt: %v", err)
	}

	req, err := http.NewRequest(http.MethodGet, testServer.URL+"/api/agents/foreign", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Workspace-ID", otherWS)
	resp, err := testServer.Client().Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("超管读治理清单应 200，got %d", resp.StatusCode)
	}
	// 响应必须是治理清单数组（不是某个 agent 的 404/400 兜底）。
	var entries []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		t.Fatalf("decode governance list: %v", err)
	}
	// 失效行不被隐去，归属标注照常给出。
	var found map[string]any
	for _, entry := range entries {
		if entry["agent_id"] == agentID {
			found = entry
			break
		}
	}
	if found == nil {
		t.Fatalf("超管读清单时失效行不得被隐去：%v", entries)
	}
	if found["archived"] != true {
		t.Fatalf("归档的智能体应标 archived：%v", found)
	}
	if found["sharer_left"] != true {
		t.Fatalf("非成员的分享人应标 sharer_left：%v", found)
	}
}

// 超管对凭据确认策略的读写（I2）：权限与 foreign-agent-policy 共用 requireAdmin，
// 超管经中间件合成 owner 后可管理**非成员**工作区的策略。
func TestSuperAdminManagesCredentialSharingPolicy(t *testing.T) {
	if testServer == nil || testPool == nil {
		t.Skip("no test server")
	}
	ctx := context.Background()

	var otherWS string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Super Admin Credential Policy', 'super-admin-credential-policy', '', 'SAC')
		RETURNING id
	`).Scan(&otherWS); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, otherWS)
	})

	// A super admin with no member row in the target workspace: the request
	// only passes if middleware synthesizes the owner-role member.
	var adminID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO "user" (name, email, is_super_admin)
		VALUES ('Super Admin Credential Policy', 'super-admin-credential-policy@multica.test', TRUE)
		RETURNING id
	`).Scan(&adminID); err != nil {
		t.Fatalf("insert super admin: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, adminID)
	})

	token, err := generateTestJWT(adminID, "super-admin-credential-policy@multica.test", "Super Admin Credential Policy")
	if err != nil {
		t.Fatalf("generate jwt: %v", err)
	}

	call := func(method string, body any) (int, map[string]any) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, testServer.URL+"/api/credential-sharing-policy", reader)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Workspace-ID", otherWS)
		req.Header.Set("Content-Type", "application/json")
		resp, err := testServer.Client().Do(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s response: %v", method, err)
		}
		return resp.StatusCode, out
	}

	if code, out := call(http.MethodGet, nil); code != http.StatusOK || out["mode"] != "off" {
		t.Fatalf("超管 GET 默认应为 200 off，got %d %v", code, out)
	}
	if code, out := call(http.MethodPut, map[string]any{"mode": "required"}); code != http.StatusOK || out["mode"] != "required" {
		t.Fatalf("超管 PUT required 应 200 required，got %d %v", code, out)
	}
	if code, out := call(http.MethodGet, nil); code != http.StatusOK || out["mode"] != "required" {
		t.Fatalf("超管 GET 应读到 required，got %d %v", code, out)
	}
}
