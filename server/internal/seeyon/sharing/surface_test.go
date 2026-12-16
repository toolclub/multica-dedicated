// 凭据接触面推导的表驱动测试（spec FR13 / AC7）。by AI.Coding
package sharing

import (
	"encoding/json"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentsecret"
)

func TestDeriveSurface(t *testing.T) {
	mcp := json.RawMessage(`{
      "mcpServers": {
        "ops-platform-mcp": {
          "url": "https://ops-platform.example.invalid/api/v1/mcp/",
          "headers": { "Authorization": "Bearer $OPS_TOKEN" }
        },
        "doc-rag": {
          "url": "https://ai-doc.example.invalid/api/mcp?k=$API_KEY",
          "headers": { "X-Static": "no-ref-here" }
        }
      }
    }`)

	t.Run("请求头与 URL 查询参数两类注入位置都被识别", func(t *testing.T) {
		got := DeriveSurface(mcp, nil, nil, nil)
		want := map[string]Target{
			"header Authorization": {Address: "https://ops-platform.example.invalid/api/v1/mcp/", Injection: "header Authorization", Names: []string{"OPS_TOKEN"}},
			"url query":            {Address: "https://ai-doc.example.invalid/api/mcp", Injection: "url query", Names: []string{"API_KEY"}},
		}
		if len(got) != len(want) {
			t.Fatalf("got %d targets, want %d: %+v", len(got), len(want), got)
		}
		for _, tg := range got {
			w, ok := want[tg.Injection]
			if !ok {
				t.Fatalf("意外注入位置: %+v", tg)
			}
			if tg.Address != w.Address || len(tg.Names) != 1 || tg.Names[0] != w.Names[0] {
				t.Fatalf("target = %+v, want %+v", tg, w)
			}
		}
	})

	t.Run("自定义环境变量与启动参数", func(t *testing.T) {
		got := DeriveSurface(nil, map[string]string{"OPS_HOST": "https://x/$OPS_TOKEN"}, []string{"--token=$OPS_TOKEN"}, nil)
		if len(got) != 2 {
			t.Fatalf("got %d targets, want 2: %+v", len(got), got)
		}
		seen := map[string]bool{}
		for _, tg := range got {
			seen[tg.Injection] = true
			if len(tg.Names) != 1 || tg.Names[0] != "OPS_TOKEN" {
				t.Fatalf("names = %v", tg.Names)
			}
		}
		if !seen["env OPS_HOST"] || !seen["args"] {
			t.Fatalf("注入位置缺失: %+v", got)
		}
	})

	t.Run("无变量引用时返回空", func(t *testing.T) {
		got := DeriveSurface(json.RawMessage(`{"mcpServers":{"a":{"url":"https://x/y","headers":{"X":"static"}}}}`), map[string]string{"A": "b"}, []string{"--flag"}, nil)
		if len(got) != 0 {
			t.Fatalf("want empty, got %+v", got)
		}
	})

	t.Run("GITLAB_TOKEN 标注为部署配置且不暴露值", func(t *testing.T) {
		got := DeriveSurface(nil, map[string]string{"GIT": "$GITLAB_TOKEN"}, nil, []string{"gitlab.example.invalid"})
		if len(got) != 1 {
			t.Fatalf("want 1 deployment target, got %+v", got)
		}
		if !got[0].Deployment || got[0].Address != "gitlab.example.invalid" {
			t.Fatalf("deployment target = %+v", got[0])
		}
		// 返回值里不得出现配置里的其它内容或任何值
		for _, tg := range got {
			if tg.Address == "$GITLAB_TOKEN" || tg.Injection == "$GITLAB_TOKEN" {
				t.Fatalf("泄漏了引用本身: %+v", tg)
			}
		}
	})
}

// 接触面排序必须全字段确定。Go 的 map 遍历顺序随机：只按 Injection 排序时，
// 两个 server 用同一个注入位置（都用 headers.Authorization）会推导出两种顺序，
// 进而把"同一份配置"判成"接触面变了"，给接收方发假通知（实测 300 次里 57 次）。
func TestDeriveSurfaceIsDeterministic(t *testing.T) {
	raw := []byte(`{"mcpServers":{
		"b":{"url":"https://b.example.com/mcp/","headers":{"Authorization":"Bearer $TOKEN"}},
		"a":{"url":"https://a.example.com/mcp/","headers":{"Authorization":"Bearer $TOKEN"}}}}`)

	first := DeriveSurface(raw, nil, nil, nil)
	if len(first) != 2 {
		t.Fatalf("want 2 targets, got %d: %+v", len(first), first)
	}
	for i := 0; i < 200; i++ {
		got := DeriveSurface(raw, nil, nil, nil)
		if !targetsEqual(first, got) {
			t.Fatalf("第 %d 次推导顺序不同：%+v vs %+v", i, first, got)
		}
	}

	// 同一份配置与自己比，必须是"没变"。
	before := agentsecret.Settings{McpConfig: raw}
	for i := 0; i < 200; i++ {
		if CredentialSurfaceChanged(before, before, nil) {
			t.Fatalf("第 %d 次把同一份配置判成了接触面变更", i)
		}
	}
}
