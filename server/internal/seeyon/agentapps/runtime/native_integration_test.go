//go:build agentintegration

package appsruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/callbackurl"
)

func TestManagedCodexFigmaToolWithoutModel(t *testing.T) {
	executable := nativeIntegrationExecutable(t)
	home := os.Getenv("MULTICA_FIGMA_NATIVE_HOME")
	if !filepath.IsAbs(home) || filepath.Base(home) != "home" {
		t.Fatal("set MULTICA_FIGMA_NATIVE_HOME to the dedicated authorized test account home")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	scope := filepath.Dir(home)
	lock, err := acquireScopeLock(ctx, scope, false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := rejectUnfinishedTask(scope); err != nil {
		t.Fatal(err)
	}
	app := adapters["figma"]
	if _, err := readCredentialEntries(filepath.Join(home, ".credentials.json"), app); err != nil {
		t.Fatal(err)
	}
	rpc, err := startIsolatedCodex(ctx, executable, home)
	if err != nil {
		t.Fatal(err)
	}
	account := &codexAccountClient{app: app, dir: home, rpc: rpc}
	defer account.Close()
	catalog, err := account.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	config, stop, err := serveNativeAccountTools(ctx, "figma", catalog.Tools, []string{"whoami"}, account)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	var mcp struct {
		Servers map[string]struct{ URL string } `json:"mcpServers"`
	}
	if err := json.Unmarshal(config, &mcp); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		name      string
		errorCode int
	}{{"get_metadata", -32602}, {"whoami", 0}} {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + check.name + `","arguments":{}}}`
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcp.Servers["figma"].URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Result struct {
				Content []json.RawMessage
				IsError bool
			}
			Error struct{ Code int }
		}
		err = json.NewDecoder(resp.Body).Decode(&reply)
		resp.Body.Close()
		if err != nil || reply.Error.Code != check.errorCode || check.errorCode == 0 && (reply.Result.IsError || len(reply.Result.Content) == 0) {
			t.Fatalf("unexpected broker result for %s: error code %d, content blocks %d", check.name, reply.Error.Code, len(reply.Result.Content))
		}
	}
}

func nativeIntegrationExecutable(t *testing.T) string {
	t.Helper()
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to permit native CLI and Figma access")
	}
	executable := os.Getenv("MULTICA_CODEX_EXECUTABLE")
	if executable == "" {
		t.Fatal("set MULTICA_CODEX_EXECUTABLE to the intended native Codex executable")
	}
	return executable
}

func TestNativeCodexAuthorizationProtocol(t *testing.T) {
	executable := nativeIntegrationExecutable(t)
	manager, err := New(Config{Root: t.TempDir(), LoginTimeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	command := testCommand()
	result := manager.Handle(ctx, command, executable)
	command.Action = "connect_poll"
	for result.Status == "pending" && ctx.Err() == nil {
		time.Sleep(200 * time.Millisecond)
		result = manager.Handle(ctx, command, "")
	}
	if result.Status != "awaiting_authorization" || result.AuthorizationURL == "" || result.RedirectURI == "" {
		t.Fatalf("native OAuth RPC failed: status=%s code=%s", result.Status, result.ErrorCode)
	}
	t.Log("native mcpServer/oauth/login returned a validated Figma authorization URL and loopback callback")
}

func TestNativeCodexExistingAccountCatalog(t *testing.T) {
	executable := nativeIntegrationExecutable(t)
	home := os.Getenv("MULTICA_FIGMA_NATIVE_HOME")
	if home == "" {
		t.Fatal("set MULTICA_FIGMA_NATIVE_HOME to the intentionally authorized native home")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	rpc, err := startNative(ctx, executable, home)
	if err != nil {
		t.Fatal("native app-server start failed")
	}
	defer rpc.Close()
	result, err := readCatalog(ctx, rpc, adapters["figma"])
	if err != nil || result.Status != "connected" {
		t.Fatalf("native authorized catalog discovery failed: %s", fixedError(err))
	}
	found := false
	for _, tool := range result.Tools {
		if tool.Name == "whoami" {
			found = true
		}
	}
	if !found {
		t.Fatal("official Figma catalog omitted whoami")
	}
	t.Logf("native authorized catalog tools=%d resources=%d", len(result.Tools), result.ResourceCount)
}

func TestNativeCodexPlatformRedirectProtocol(t *testing.T) {
	executable := nativeIntegrationExecutable(t)
	manager, err := New(Config{Root: t.TempDir(), LoginTimeout: 45 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	command := testCommand()
	command.OAuthRedirectURI = "http://127.0.0.1:18278/callback"
	if override := os.Getenv("MULTICA_FIGMA_TEST_REDIRECT_URI"); override != "" {
		command.OAuthRedirectURI = override
	}
	result := manager.Handle(ctx, command, executable)
	command.Action = "connect_poll"
	for result.Status == "pending" && ctx.Err() == nil {
		time.Sleep(200 * time.Millisecond)
		result = manager.Handle(ctx, command, "")
	}
	if result.Status != "awaiting_authorization" || !callbackurl.Matches(result.RedirectURI, command.OAuthRedirectURI) {
		t.Fatalf("native platform redirect registration failed: status=%s code=%s", result.Status, result.ErrorCode)
	}
	t.Log("native OAuth registration accepted the configured platform redirect URI")
}
