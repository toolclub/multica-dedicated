package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestNativeOpenCodeExtractionUsesConfiguredWireModel(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "vendor/glm-5.4" || r.Header.Get("Authorization") != "Bearer native-test" || r.URL.Path != "/v1/chat/completions" {
			t.Error("incorrect upstream model or credentials")
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer gateway.Close()
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, k := range []string{"OPENAI_API_KEY", "OPENAI_BASE_URL", "MULTICA_OPENCODE_MEMORY_BASE_URL", "OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR", "OPENCODE_CONFIG_CONTENT", "OPENCODE_AUTH_CONTENT", "OPENCODE_CONSOLE_TOKEN"} {
		t.Setenv(k, "")
	}
	t.Setenv("ENTERPRISE_API_KEY", "native-test")
	configDir := filepath.Join(home, "opencode")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	writePiExtractionConfig(t, configDir, "opencode.json", map[string]any{"model": "enterprise/alias", "provider": map[string]any{
		"enterprise": map[string]any{"npm": "@ai-sdk/openai-compatible", "blacklist": []string{"blocked"}, "options": map[string]string{"baseURL": gateway.URL + "/v1", "apiKey": "{env:ENTERPRISE_API_KEY}"}, "models": map[string]any{"alias": map[string]string{"id": "vendor/glm-5.4"}, "configured": map[string]any{}, "blocked": map[string]any{}, "other": map[string]any{"headers": map[string]string{"authorization": "different"}}}},
	}})
	if _, ok := runtimeExtractionProvider("opencode", AgentEntry{}, "opencode v2.0.10", ""); ok {
		t.Fatal("registered a v2 service from v1 config")
	}
	p, ok := runtimeExtractionProvider("opencode", AgentEntry{}, "1.19.6", "")
	if !ok {
		t.Fatal("native connection unavailable")
	}
	for _, id := range []string{"alias", "missing/alias", "enterprise/other", "enterprise/blocked"} {
		if _, ok := p.catalog.selectModel(id); ok {
			t.Fatal("unverified alias accepted", id)
		}
	}
	model, ok := p.catalog.selectModel("enterprise/configured")
	if !ok || model.model != "configured" {
		t.Fatal("used namespace as a wire model")
	}
	model, ok = p.catalog.selectModel("enterprise/alias")
	if !ok {
		t.Fatal("missing explicit alias")
	}
	body, err := model.complete(context.Background(), model.model, "summarize", "current material", 512)
	if err != nil || body != "ok" {
		t.Fatalf("native completion: %s %v", body, err)
	}
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, ".opencode", "skills", "multica-platform"), 0700); err != nil {
		t.Fatal(err)
	}
	task := Task{StartClaimSupported: true, SeeyonExtractionRoute: p.route(), Agent: &AgentData{Model: "enterprise/alias"}, ChatSessionID: "chat", ChatMessage: "Check confirmed policy"}
	origin := func() bool {
		return foregroundExtractionOrigin(task, "opencode", AgentEntry{}, "1.19.6", "d", &execenv.Environment{WorkDir: work}) != nil
	}
	if !origin() {
		t.Fatal("managed skills directory disabled extraction")
	}
	writePiExtractionConfig(t, work, "opencode.json", map[string]any{"mcp": map[string]any{}})
	if !origin() {
		t.Fatal("MCP-only configuration disabled extraction")
	}
	writePiExtractionConfig(t, work, "opencode.json", map[string]any{"provider": map[string]any{}})
	if origin() {
		t.Fatal("project routing override accepted")
	}
	t.Setenv("MULTICA_OPENCODE_MEMORY_BASE_URL", "https://different.example/v1")
	if _, ok := extractionProvider("opencode", ""); ok {
		t.Fatal("inconsistent endpoint pin ignored")
	}
}

func TestOpenCodeSkipsHigherPriorityOrganizationRoute(t *testing.T) {
	cli, e := exec.LookPath("sqlite3")
	if e != nil {
		t.Skip("requires SQLite CLI for read-only metadata check")
	}
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	for _, k := range []string{"OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR", "OPENCODE_CONFIG_CONTENT", "OPENCODE_AUTH_CONTENT", "OPENCODE_CONSOLE_TOKEN", "OPENCODE_TEST_MANAGED_CONFIG_DIR", "OPENCODE_DB"} {
		t.Setenv(k, "")
	}
	dir := filepath.Join(data, "opencode")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	db := filepath.Join(dir, "opencode.db")
	write := func(sql string) {
		t.Helper()
		if b, e := exec.Command(cli, "-batch", "-init", os.DevNull, db, sql).CombinedOutput(); e != nil {
			t.Fatalf("sqlite fixture: %s %v", b, e)
		}
	}
	write("CREATE TABLE account_state(id integer primary key, active_account_id text, active_org_id text);")
	if !openCodeLocalRoute() {
		t.Fatal("unconnected account disabled static config")
	}
	write("INSERT INTO account_state VALUES(1,'account','organization');")
	if openCodeLocalRoute() {
		t.Fatal("managed organization config ignored")
	}
	write("DELETE FROM account_state;")
	t.Setenv("OPENCODE_AUTH_CONTENT", "{}")
	if openCodeLocalRoute() {
		t.Fatal("ignored remote auth config")
	}
}
