package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractionRouteRefreshWithoutCLIVersionChange(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("OPENAI_API_KEY", "")
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = 'fixture'\nopenai_base_url = 'https://example.invalid/v1'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fx := newVersionRefreshFixtureWith(t, func(fx *batchFixture) { fx.enableStableRuntimeIDs() })
	d := fx.daemon
	restarts := trackRestarts(t, d)
	ctx := context.Background()
	route := func(ws string) string {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.workspaces[ws].builtinRegistrations["codex"].extractionRoute
	}
	ws1, ws2 := "ws-1", "ws-2"
	id := fx.runtimeIDFor(ws1, "codex")
	if id == "" || route(ws1) != "" || route(ws2) != "" {
		t.Fatal("initial offline extraction state was not recorded")
	}
	t.Setenv("OPENAI_API_KEY", "first-fixture")
	fx.failRegisterFor(ws2, true)
	d.refreshAgentVersions(ctx)
	first := route(ws1)
	if first == "" || route(ws2) != "" {
		t.Fatal("failed workspace incorrectly acknowledged login")
	}
	fx.failRegisterFor(ws2, false)
	count := fx.registerCallCount()
	d.refreshAgentVersions(ctx)
	if got := fx.registerCallCount() - count; got != 1 || route(ws2) != first {
		t.Fatal("did not repair only the workspace whose registration failed")
	}
	t.Setenv("OPENAI_API_KEY", "second-fixture")
	d.refreshAgentVersions(ctx)
	second := route(ws1)
	if second == "" || second == first || route(ws2) != second {
		t.Fatal("new account route not registered")
	}
	t.Setenv("OPENAI_API_KEY", "")
	d.refreshAgentVersions(ctx)
	if route(ws1) != "" || route(ws2) != "" {
		t.Fatal("logout did not clear extraction registration")
	}
	count = fx.registerCallCount()
	d.refreshAgentVersions(ctx)
	if fx.registerCallCount() != count || fx.runtimeIDFor(ws1, "codex") != id || restarts.Load() != 0 {
		t.Fatal("unchanged registration caused runtime churn")
	}
}
