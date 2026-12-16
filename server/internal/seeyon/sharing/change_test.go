// 改动分类的纯函数测试：哪些变更立即单发、哪些合并、哪些不打扰（spec FR11）。 by AI.Coding
package sharing

import (
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/util"
)

// pgUUID 把字符串转成 pgtype.UUID（测试里造运行时 id 用）。
func pgUUID(s string) pgtype.UUID { return util.MustParseUUID(s) }

func agentWith(mutate func(a *agentsecret.Settings)) agentsecret.Settings {
	a := agentsecret.Settings{
		Name:         "ops-platform",
		Instructions: "使用 $OPS_TOKEN 访问运维平台。",
		McpConfig:    []byte(`{"mcpServers":{"ops":{"url":"https://ops.example.com/api/v1/mcp/","headers":{"Authorization":"Bearer $OPS_TOKEN"}}}}`),
	}
	if mutate != nil {
		mutate(&a)
	}
	return a
}

func TestChangeKindsSplitsSurfaceFromOther(t *testing.T) {
	base := agentWith(nil)

	t.Run("新增一个注入地址算接触面变更", func(t *testing.T) {
		after := agentWith(func(a *agentsecret.Settings) {
			a.McpConfig = []byte(`{"mcpServers":{"ops":{"url":"https://ops.example.com/api/v1/mcp/","headers":{"Authorization":"Bearer $OPS_TOKEN","X-Tenant":"$TENANT_ID"}}}}`)
		})
		surface, other := ChangeKinds(base, after, nil)
		if !slices.Contains(surface, KindExternalAddr) {
			t.Fatalf("surface = %v，应含外部地址或注入位置", surface)
		}
		if slices.Contains(surface, KindInstructions) || slices.Contains(other, KindExternalAddr) {
			t.Fatalf("分组错：surface=%v other=%v", surface, other)
		}
	})

	t.Run("换了运行时算接触面变更", func(t *testing.T) {
		before := agentWith(func(a *agentsecret.Settings) { a.RuntimeID = pgUUID("11111111-1111-1111-1111-111111111111") })
		after := agentWith(func(a *agentsecret.Settings) { a.RuntimeID = pgUUID("22222222-2222-2222-2222-222222222222") })
		surface, _ := ChangeKinds(before, after, nil)
		if !slices.Contains(surface, KindRuntime) {
			t.Fatalf("surface = %v，应含运行时", surface)
		}
	})

	t.Run("只改指令归入可合并的一类", func(t *testing.T) {
		after := agentWith(func(a *agentsecret.Settings) { a.Instructions = "改过的指令" })
		surface, other := ChangeKinds(base, after, nil)
		if len(surface) != 0 {
			t.Fatalf("只改指令不该产生接触面变更：%v", surface)
		}
		if !slices.Contains(other, KindInstructions) {
			t.Fatalf("other = %v，应含指令", other)
		}
	})

	t.Run("只改展示字段不打扰", func(t *testing.T) {
		after := agentWith(func(a *agentsecret.Settings) { a.Name = "改个名字" })
		surface, other := ChangeKinds(base, after, nil)
		if len(surface) != 0 || len(other) != 0 {
			t.Fatalf("只改展示字段不该通知：surface=%v other=%v", surface, other)
		}
	})

	t.Run("引用变量变化算接触面变更", func(t *testing.T) {
		after := agentWith(func(a *agentsecret.Settings) { a.Instructions = "使用 $OPS_TOKEN 与 $NEW_SECRET。" })
		surface, _ := ChangeKinds(base, after, nil)
		if !slices.Contains(surface, KindVariableRefs) {
			t.Fatalf("surface = %v，应含引用的变量", surface)
		}
	})
}

func TestCredentialSurfaceChangedIgnoresKeyOrder(t *testing.T) {
	before := agentWith(nil)
	after := agentWith(func(a *agentsecret.Settings) {
		// 同样的接触面，只是键序与空白不同：不算变更。
		a.McpConfig = []byte(`{"mcpServers": {"ops": {"headers": {"Authorization": "Bearer $OPS_TOKEN"}, "url": "https://ops.example.com/api/v1/mcp/"}}}`)
	})
	if CredentialSurfaceChanged(before, after, nil) {
		t.Fatalf("键序变化不应判为接触面变更")
	}
}
