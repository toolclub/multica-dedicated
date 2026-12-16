// 治理端点的"真实路由"可达性测试（Seeyon 专属）。
//
// 为什么需要它：治理端点的处理器单测是直接调用方法的，绕过了 chi 路由树。
// 一旦把 sharing.Register 挂进 /api/agents/{id} 子路由，注册的绝对路径会变成
// /api/agents/{id}/api/... —— 处理器单测照样全绿，生产上却全是 404。
//
// 只断言"不是 404"还不够：/api/agents/foreign 会被 /api/agents/{id} 这个参数
// 路由接走，然后由 GetAgent 回一个 400。所以这里带着真实凭证调用，断言拿到的是
// 治理端点自己的响应。 by AI.Coding
package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSeeyonSharingRoutesAreReachable(t *testing.T) {
	if testServer == nil {
		t.Skip("no test server")
	}
	const zero = "00000000-0000-0000-0000-000000000000"
	ws := "?workspace_id=" + testWorkspaceID

	readBody := func(resp *http.Response) string {
		t.Helper()
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		return string(body)
	}

	// 1) 治理清单：必须落到 ListGovernance（数组），而不是被 /api/agents/{id} 接走。
	resp := authRequest(t, http.MethodGet, "/api/agents/foreign"+ws, nil)
	body := readBody(resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/agents/foreign = %d，期望 200（治理清单）；响应：%s", resp.StatusCode, body)
	}
	var entries []map[string]any
	if err := json.Unmarshal([]byte(body), &entries); err != nil {
		t.Fatalf("GET /api/agents/foreign 不是治理清单数组：%v（%s）", err, body)
	}

	// 2) 策略读写：绝对路径，挂错层会直接 404。
	resp = authRequest(t, http.MethodGet, "/api/foreign-agent-policy"+ws, nil)
	body = readBody(resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/foreign-agent-policy = %d，期望 200；响应：%s", resp.StatusCode, body)
	}
	var policy map[string]any
	if err := json.Unmarshal([]byte(body), &policy); err != nil {
		t.Fatalf("策略响应不是 JSON：%v（%s）", err, body)
	}
	if _, ok := policy["policy"]; !ok {
		t.Fatalf("策略响应缺少 policy 字段：%s", body)
	}
	resp = authRequest(t, http.MethodPut, "/api/foreign-agent-policy"+ws, map[string]any{"policy": "allow"})
	body = readBody(resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/foreign-agent-policy = %d，期望 200；响应：%s", resp.StatusCode, body)
	}

	// 2b) Credential-sharing policy: the same absolute-path registration. A
	// mis-mounted route would 404 here even though the handler unit test
	// passes. Leave the fixture back at off so later integration tests keep
	// the compatibility default.
	resp = authRequest(t, http.MethodGet, "/api/credential-sharing-policy"+ws, nil)
	body = readBody(resp)
	var credentialPolicy map[string]any
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/credential-sharing-policy = %d，期望 200；响应：%s", resp.StatusCode, body)
	}
	if err := json.Unmarshal([]byte(body), &credentialPolicy); err != nil {
		t.Fatalf("凭据确认策略响应不是 JSON：%v（%s）", err, body)
	}
	if _, ok := credentialPolicy["mode"]; !ok {
		t.Fatalf("凭据确认策略响应缺少 mode 字段：%s", body)
	}
	resp = authRequest(t, http.MethodPut, "/api/credential-sharing-policy"+ws, map[string]any{"mode": "required"})
	body = readBody(resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"required"`) {
		t.Fatalf("PUT /api/credential-sharing-policy required = %d %s，期望 200 required", resp.StatusCode, body)
	}
	resp = authRequest(t, http.MethodGet, "/api/credential-sharing-policy"+ws, nil)
	body = readBody(resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"required"`) {
		t.Fatalf("GET /api/credential-sharing-policy = %d %s，期望已生效的 required", resp.StatusCode, body)
	}
	resp = authRequest(t, http.MethodPut, "/api/credential-sharing-policy"+ws, map[string]any{"mode": "off"})
	body = readBody(resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"off"`) {
		t.Fatalf("PUT /api/credential-sharing-policy off = %d %s，期望 200 off", resp.StatusCode, body)
	}

	// 2d) Member credential-destination audit (sub-requirement 10). Same
	// absolute-path registration and member-readable, so a mis-mounted route
	// would 404 (or be swallowed by /api/agents/{id}) even though the handler
	// unit test passes. The test user is the workspace owner here.
	resp = authRequest(t, http.MethodGet, "/api/sharing/credential-usage"+ws, nil)
	body = readBody(resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/sharing/credential-usage = %d，期望 200；响应：%s", resp.StatusCode, body)
	}
	var credentialUsage map[string]any
	if err := json.Unmarshal([]byte(body), &credentialUsage); err != nil {
		t.Fatalf("凭据去向响应不是 JSON：%v（%s）", err, body)
	}
	if _, ok := credentialUsage["summary"]; !ok {
		t.Fatalf("凭据去向响应缺少 summary 字段：%s", body)
	}
	if _, ok := credentialUsage["entries"]; !ok {
		t.Fatalf("凭据去向响应缺少 entries 字段：%s", body)
	}

	// 3) 发布方摘要：用不存在的智能体，但必须拿到治理端点自己的 404 语义，
	//    而不是 chi 的"没有这条路由"。
	resp = authRequest(t, http.MethodGet, "/api/agents/"+zero+"/share-usage"+ws, nil)
	body = readBody(resp)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "agent_not_found") {
		t.Fatalf("GET /api/agents/{id}/share-usage = %d %s，期望 404 agent_not_found", resp.StatusCode, body)
	}

	// 4) 状态决策：拿一个真实智能体，用非法状态触发 400——证明请求进了 DecideShare。
	resp = authRequest(t, http.MethodGet, "/api/agents"+ws, nil)
	body = readBody(resp)
	var agents []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &agents); err != nil || len(agents) == 0 {
		t.Fatalf("无法取到测试智能体：%v（%s）", err, body)
	}
	resp = authRequest(t, http.MethodPatch,
		"/api/agents/"+agents[0].ID+"/shares/"+testWorkspaceID+ws,
		map[string]any{"status": "bogus"})
	body = readBody(resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid_status") {
		t.Fatalf("PATCH /api/agents/{id}/shares/{wid} = %d %s，期望 400 invalid_status", resp.StatusCode, body)
	}
}
