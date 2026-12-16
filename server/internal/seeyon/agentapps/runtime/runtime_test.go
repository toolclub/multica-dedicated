package appsruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/pelletier/go-toml/v2"
)

func TestMain(m *testing.M) {
	if os.Getenv("MULTICA_AGENTAPP_TEST_NATIVE") == "1" {
		runTestNative()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The subprocess is this test's own executable. Default tests neither look up
// an installed CLI nor touch model/provider accounts.
func runTestNative() {
	var mu sync.Mutex
	write := func(value any) { mu.Lock(); defer mu.Unlock(); _ = json.NewEncoder(os.Stdout).Encode(value) }
	scanner := bufio.NewScanner(os.Stdin)
	loginFailed := false
	for scanner.Scan() {
		var request struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || request.ID == nil {
			continue
		}
		var result any = map[string]any{}
		switch request.Method {
		case "mcpServer/oauth/login":
			if os.Getenv("MULTICA_AGENTAPP_TEST_RETRY_LOGIN") == "1" && !loginFailed {
				loginFailed = true
				write(map[string]any{"id": *request.ID, "error": map[string]any{"code": -32000, "message": "temporary OAuth discovery failure"}})
				continue
			}
			var config map[string]any
			configRaw, _ := os.ReadFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"))
			_ = toml.Unmarshal(configRaw, &config)
			address := "127.0.0.1:0"
			if port, ok := config["mcp_oauth_callback_port"].(int64); ok {
				address = fmt.Sprintf("127.0.0.1:%d", port)
			}
			listener, err := net.Listen("tcp", address)
			if err != nil {
				os.Exit(2)
			}
			state := "native-test-state-0123456789"
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("state") != state {
					w.WriteHeader(400)
					return
				}
				home := os.Getenv("CODEX_HOME")
				_ = writeJSON(filepath.Join(home, ".credentials.json"), fakeCredentials("initial-refresh"))
				w.WriteHeader(200)
				write(map[string]any{"method": "mcpServer/oauthLogin/completed", "params": map[string]any{"name": "figma", "loginId": "native-login-1", "success": true}})
			})}
			go func() { _ = server.Serve(listener) }()
			redirect := "http://" + listener.Addr().String() + "/callback"
			if public, ok := config["mcp_oauth_callback_url"].(string); ok {
				redirect = public
			}
			query := url.Values{"client_id": {"test-native-client"}, "state": {state}, "resource": {"https://mcp.figma.com/mcp"}, "redirect_uri": {redirect}}
			result = map[string]any{"authorizationUrl": "https://www.figma.com/oauth/mcp?" + query.Encode(), "loginId": "native-login-1"}
		case "mcpServerStatus/list":
			auth := "notLoggedIn"
			tools := map[string]any{}
			if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), ".credentials.json")); err == nil {
				auth = "oAuth"
				tools["whoami"] = map[string]any{"name": "whoami", "description": "Inspect the connected account", "inputSchema": map[string]any{"type": "object"}}
			}
			result = map[string]any{"data": []any{map[string]any{"name": "figma", "authStatus": auth, "tools": tools, "resources": []any{map[string]any{"uri": "test:resource"}}}}}
		}
		write(map[string]any{"id": *request.ID, "result": result})
	}
}

func fakeCredentials(refresh string) map[string]any {
	return map[string]any{"figma-key": map[string]any{"server_name": "figma", "server_url": "https://mcp.figma.com/mcp", "access_token": "test-access", "refresh_token": refresh}}
}

func testCommand() protocol.AgentAppCommand {
	return protocol.AgentAppCommand{
		PluginID: "figma", AgentID: "10000000-0000-4000-8000-000000000001", RuntimeID: "20000000-0000-4000-8000-000000000001", Provider: "codex", AccountID: "30000000-0000-4000-8000-000000000001", OperationID: "40000000-0000-4000-8000-000000000001", Action: "connect_start",
	}
}

func TestTransientNativeLoginFailureRetriesBeforeOpeningAuthorization(t *testing.T) {
	manager, executable := newTestManager(t)
	defer manager.Close()
	t.Setenv("MULTICA_AGENTAPP_TEST_RETRY_LOGIN", "1")
	result := manager.Handle(context.Background(), testCommand(), executable)
	if result.Status != "awaiting_authorization" || result.AuthorizationURL == "" {
		t.Fatalf("expected the retry to create an authorization URL, got %s (%s)", result.Status, result.ErrorCode)
	}
}

func newTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	t.Setenv("MULTICA_AGENTAPP_TEST_NATIVE", "1")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	manager, err := New(Config{Root: t.TempDir(), LoginTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Close)
	return manager, executable
}

func connectTestAccount(t *testing.T, m *Manager, executable string) protocol.AgentAppCommand {
	t.Helper()
	command := testCommand()
	return completeTestConnection(t, m, executable, command)
}

func completeTestConnection(t *testing.T, m *Manager, executable string, command protocol.AgentAppCommand) protocol.AgentAppCommand {
	t.Helper()
	command.Action = "connect_start"
	result := m.Handle(context.Background(), command, executable)
	if result.Status != "awaiting_authorization" || result.AuthorizationURL == "" {
		t.Fatalf("connect start: %#v", result)
	}
	if duplicate := m.Handle(context.Background(), command, executable); duplicate.AuthorizationURL != result.AuthorizationURL {
		t.Fatal("duplicate connect operation changed its native login")
	}
	authorization, err := url.Parse(result.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	command.Action = "connect_callback"
	command.CallbackURL = result.RedirectURI + "?" + url.Values{"state": {authorization.Query().Get("state")}, "code": {"test-code"}, "iss": {"https://api.figma.com"}}.Encode()
	result = m.Handle(context.Background(), command, executable)
	if duplicate := m.Handle(context.Background(), command, executable); duplicate.Status == "failed" {
		t.Fatalf("duplicate callback was not idempotent: %#v", duplicate)
	}
	deadline := time.Now().Add(5 * time.Second)
	for result.Status == "awaiting_authorization" && time.Now().Before(deadline) {
		command.Action = "connect_poll"
		result = m.Handle(context.Background(), command, executable)
		time.Sleep(10 * time.Millisecond)
	}
	if result.Status != "connected" || result.GrantID != command.OperationID || len(result.Tools) != 1 || result.Tools[0].Name != "whoami" || result.ResourceCount != 1 {
		t.Fatalf("connected catalog: %#v", result)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "test-access") || strings.Contains(string(raw), "test-code") {
		t.Fatal("public result leaked credentials")
	}
	command.CallbackURL = ""
	return command
}

func TestCancelledOrExpiredReauthorizationPreservesDurableGrant(t *testing.T) {
	for _, mode := range []string{"cancelled", "expired"} {
		t.Run(mode, func(t *testing.T) {
			m, executable := newTestManager(t)
			old := testCommand()
			seedLeaseAccount(t, m, old, "figma-key", "durable-old-token")
			reauth := old
			reauth.OperationID = "40000000-0000-4000-8000-000000000002"
			reauth.Action = "connect_start"
			if mode == "expired" {
				m.timeout = time.Second
			}
			if result := m.Handle(context.Background(), reauth, executable); result.Status != "awaiting_authorization" {
				t.Fatalf("reauthorization did not start: %#v", result)
			}
			scope, _ := m.scope(old)
			assertRefreshToken(t, filepath.Join(scope, "home", ".credentials.json"), "figma-key", "durable-old-token")
			if mode == "expired" {
				select {
				case <-m.operation(reauth).done:
				case <-time.After(3 * time.Second):
					t.Fatal("reauthorization did not expire")
				}
			}
			reauth.Action = "disconnect"
			if result := m.Handle(context.Background(), reauth, executable); result.Status != "disconnected" {
				t.Fatalf("reauth cleanup failed: %#v", result)
			}
			assertRefreshToken(t, filepath.Join(scope, "home", ".credentials.json"), "figma-key", "durable-old-token")
			if id, err := readGrantID(scope); err != nil || id != old.OperationID {
				t.Fatal("reauth cleanup replaced durable grant identity")
			}
			lease, err := m.AcquireTask(context.Background(), testBinding(old), TaskOptions{Home: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			if err = lease.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDelayedOperationCleanupDoesNotCancelOrDeleteNewAuthorization(t *testing.T) {
	m, executable := newTestManager(t)
	old := connectTestAccount(t, m, executable)
	next := old
	next.Action = "connect_start"
	next.OperationID = "40000000-0000-4000-8000-000000000002"
	if result := m.Handle(context.Background(), next, executable); result.Status != "awaiting_authorization" {
		t.Fatalf("new login failed: %#v", result)
	}
	old.Action = "disconnect"
	if result := m.Handle(context.Background(), old, executable); result.Status != "busy" {
		t.Fatalf("old cleanup did not respect current login lock: %#v", result)
	}
	if state := m.operation(next).snapshot(); state.Status != "awaiting_authorization" {
		t.Fatal("old cleanup cancelled a newer login")
	}
	next = completeTestConnection(t, m, executable, next)
	if result := m.Handle(context.Background(), old, executable); result.Status != "disconnected" {
		t.Fatalf("stale cleanup was not idempotent: %#v", result)
	}
	scope, _ := m.scope(next)
	if id, err := readGrantID(scope); err != nil || id != next.OperationID {
		t.Fatal("stale cleanup removed the newer grant")
	}
	if _, err := m.AcquireTask(context.Background(), testBinding(old), TaskOptions{Home: t.TempDir()}); err == nil || err.Error() != "grant_changed" {
		t.Fatalf("old DB grant used unconfirmed replacement credentials: %v", err)
	}
	lease, err := m.AcquireTask(context.Background(), testBinding(next), TaskOptions{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCompensatingReauthorizationRestoresStablePreviousGrant(t *testing.T) {
	m, executable := newTestManager(t)
	old := connectTestAccount(t, m, executable)
	scope, _ := m.scope(old)
	if err := writeJSON(filepath.Join(scope, "home", ".credentials.json"), fakeCredentials("previous-refreshed-token")); err != nil {
		t.Fatal(err)
	}
	next := old
	next.OperationID = "40000000-0000-4000-8000-000000000002"
	next = completeTestConnection(t, m, executable, next)
	next.Action = "disconnect"
	if result := m.Handle(context.Background(), next, executable); result.Status != "disconnected" {
		t.Fatalf("compensation failed: %#v", result)
	}
	assertRefreshToken(t, filepath.Join(scope, "home", ".credentials.json"), "figma-key", "previous-refreshed-token")
	var marker grantMarker
	if err := readPrivateJSON(filepath.Join(scope, "grant.json"), &marker); err != nil {
		t.Fatal(err)
	}
	if marker.GrantID != old.OperationID || marker.OperationID != "" {
		t.Fatal("compensation did not preserve stable prior grant identity")
	}
	catalog := old
	catalog.Action = "catalog"
	if result := m.Handle(context.Background(), catalog, executable); result.Status != "connected" || result.GrantID != old.OperationID {
		t.Fatalf("catalog adopted latest operation instead of durable grant: %#v", result)
	}
	old.Action = "disconnect"
	if result := m.Handle(context.Background(), old, executable); result.Status != "disconnected" {
		t.Fatalf("late prior cleanup failed: %#v", result)
	}
	assertRefreshToken(t, filepath.Join(scope, "home", ".credentials.json"), "figma-key", "previous-refreshed-token")
	lease, err := m.AcquireTask(context.Background(), testBinding(old), TaskOptions{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
	old.OperationID = ""
	if result := m.Handle(context.Background(), old, executable); result.Status != "disconnected" {
		t.Fatalf("full account disconnect failed: %#v", result)
	}
	if _, err := os.Stat(filepath.Join(scope, "home")); !os.IsNotExist(err) {
		t.Fatal("full account disconnect retained credentials")
	}
}

func TestGrantCommitJournalAndMissingMarkerFenceTasks(t *testing.T) {
	m, executable := newTestManager(t)
	command := testCommand()
	seedLeaseAccount(t, m, command, "figma-key", "existing")
	scope, _ := m.scope(command)
	if err := writeJSON(filepath.Join(scope, "grant-commit.json"), grantMarker{OperationID: command.OperationID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AcquireTask(context.Background(), testBinding(command), TaskOptions{Home: t.TempDir()}); err == nil || err.Error() != "credential_recovery_required" {
		t.Fatalf("partial grant commit was used: %v", err)
	}
	command.Action = "disconnect"
	command.OperationID = ""
	if result := m.Handle(context.Background(), command, executable); result.ErrorCode != "credential_recovery_required" {
		t.Fatal("full disconnect cleared uncertain grant journal")
	}
	if err := os.Remove(filepath.Join(scope, "grant-commit.json")); err != nil {
		t.Fatal(err)
	}
	emptyBinding := testBinding(command)
	if _, err := m.AcquireTask(context.Background(), emptyBinding, TaskOptions{Home: t.TempDir()}); err == nil || err.Error() != "grant_changed" {
		t.Fatalf("empty DB grant bypassed a nonempty native marker: %v", err)
	}
	if err := writeJSON(filepath.Join(scope, "grant.json"), grantMarker{}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AcquireTask(context.Background(), emptyBinding, TaskOptions{Home: t.TempDir()}); err == nil || err.Error() != "credential_recovery_required" {
		t.Fatalf("empty native marker was treated as legacy: %v", err)
	}
	if err := os.Remove(filepath.Join(scope, "grant.json")); err != nil {
		t.Fatal(err)
	}
	lease, err := m.AcquireTask(context.Background(), emptyBinding, TaskOptions{Home: t.TempDir()})
	if err != nil {
		t.Fatalf("existing unmarked native scope could not be upgraded: %v", err)
	}
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
}

func testBinding(command protocol.AgentAppCommand) protocol.AgentAppTaskBinding {
	return protocol.AgentAppTaskBinding{GrantID: command.OperationID, PluginID: command.PluginID, AgentID: command.AgentID, RuntimeID: command.RuntimeID, Provider: command.Provider, AuthorizationProvider: command.AuthorizationProvider, AuthorizationRuntimeID: command.AuthorizationRuntimeID, AccountID: command.AccountID, EnabledTools: []string{"whoami"}, Revision: 1}
}

func TestNativeAuthorizationCatalogAndTaskRefresh(t *testing.T) {
	m, executable := newTestManager(t)
	command := connectTestAccount(t, m, executable)
	home := t.TempDir()
	lease, err := m.AcquireTask(context.Background(), testBinding(command), TaskOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	var taskConfig map[string]any
	if json.Unmarshal(lease.MCPConfig, &taskConfig) != nil {
		t.Fatal("invalid MCP config")
	}
	if !strings.Contains(string(lease.MCPConfig), `"enabled_tools":["whoami"]`) {
		t.Fatal("tool selection was not passed to the native client")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err = m.AcquireTask(ctx, testBinding(command), TaskOptions{Home: t.TempDir()}); err == nil {
		t.Fatal("same native credential store ran concurrently")
	}
	command.Action = "disconnect"
	if result := m.Handle(context.Background(), command, executable); result.Status != "busy" || result.ErrorCode != "busy" {
		t.Fatalf("running account disconnected: %#v", result)
	}
	if err = writeJSON(filepath.Join(home, ".credentials.json"), fakeCredentials("refreshed-token")); err != nil {
		t.Fatal(err)
	}
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
	scope, _ := m.scope(command)
	raw, err := os.ReadFile(filepath.Join(scope, "home", ".credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "refreshed-token") {
		t.Fatal("native refresh was not persisted")
	}
	if _, err = os.Stat(filepath.Join(home, ".credentials.json")); !os.IsNotExist(err) {
		t.Fatal("finished task retained its OAuth store")
	}
	if result := m.Handle(context.Background(), command, executable); result.Status != "disconnected" {
		t.Fatalf("disconnect after release: %#v", result)
	}
	if _, err = m.AcquireTask(context.Background(), testBinding(command), TaskOptions{Home: t.TempDir()}); err == nil {
		t.Fatal("disconnected credentials were reused")
	}
}

func TestCallbackAndOperationAreScoped(t *testing.T) {
	m, executable := newTestManager(t)
	command := testCommand()
	result := m.Handle(context.Background(), command, executable)
	if result.Status != "awaiting_authorization" {
		t.Fatalf("start: %#v", result)
	}
	command.Action = "connect_callback"
	command.CallbackURL = result.RedirectURI + "?state=wrong&code=test-code"
	if result = m.Handle(context.Background(), command, executable); result.ErrorCode != "invalid_callback" {
		t.Fatalf("accepted bad state: %#v", result)
	}
	command.Action = "connect_poll"
	command.AgentID = "10000000-0000-4000-8000-000000000002"
	if result = m.Handle(context.Background(), command, executable); result.ErrorCode != "operation_expired" || result.AuthorizationURL != "" {
		t.Fatal("operation escaped its Agent scope")
	}
}

func TestTaskRejectsDifferentRuntimeAndUnknownToolsWithoutLeakingLock(t *testing.T) {
	m, executable := newTestManager(t)
	command := connectTestAccount(t, m, executable)
	binding := testBinding(command)
	binding.RuntimeID = "20000000-0000-4000-8000-000000000002"
	if _, err := m.AcquireTask(context.Background(), binding, TaskOptions{Home: t.TempDir()}); err == nil {
		t.Fatal("credentials crossed runtime identity")
	}
	binding = testBinding(command)
	binding.EnabledTools = []string{"not-approved"}
	if _, err := m.AcquireTask(context.Background(), binding, TaskOptions{Home: t.TempDir()}); err == nil {
		t.Fatal("unknown tool was enabled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	lease, err := m.AcquireTask(ctx, testBinding(command), TaskOptions{Home: t.TempDir()})
	if err != nil {
		t.Fatalf("failed preparation leaked the account lock: %v", err)
	}
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCrashedTaskJournalBlocksUnsafeReuse(t *testing.T) {
	m, executable := newTestManager(t)
	command := connectTestAccount(t, m, executable)
	home := t.TempDir()
	lease, err := m.AcquireTask(context.Background(), testBinding(command), TaskOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if err = writeJSON(filepath.Join(home, ".credentials.json"), fakeCredentials("after-crash-refresh")); err != nil {
		t.Fatal(err)
	}
	// Simulate process exit: the OS releases the lock, but deferred write-back
	// did not happen. The next lease must recover the journal first.
	lease.lock.Close()
	if _, err = m.AcquireTask(context.Background(), testBinding(command), TaskOptions{Home: t.TempDir()}); err == nil || err.Error() != "credential_recovery_required" {
		t.Fatalf("unfinished task was reused: %v", err)
	}
	command.Action = "disconnect"
	if result := m.Handle(context.Background(), command, executable); result.ErrorCode != "credential_recovery_required" {
		t.Fatalf("unknown orphan journal was cleared: %#v", result)
	}
}

func TestUnsupportedAndInvalidScopesNeverRunCLI(t *testing.T) {
	m, err := New(Config{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, provider := range []string{"pi", "cursor"} {
		command := testCommand()
		command.Provider = provider
		if result := m.Handle(context.Background(), command, "/missing/cli"); result.ErrorCode != "unsupported_provider" {
			t.Fatalf("%s: %#v", provider, result)
		}
	}
	command := testCommand()
	command.AgentID = "../../escape"
	if result := m.Handle(context.Background(), command, "/missing/cli"); result.ErrorCode != "invalid_scope" {
		t.Fatalf("scope accepted: %#v", result)
	}
}

func TestAuthorizationURLRejectsExternalRedirects(t *testing.T) {
	a := adapters["figma"]
	for _, callback := range []string{"https://evil.example/callback", "http://127.0.0.1:1234/callback?steal=1", "http://user@127.0.0.1:1234/callback"} {
		raw := "https://www.figma.com/oauth/mcp?" + url.Values{"client_id": {"own-client"}, "state": {"0123456789abcdef"}, "resource": {a.endpoint}, "redirect_uri": {callback}}.Encode()
		if _, _, err := validateAuthorizationURL(raw, a, ""); err == nil {
			t.Error(fmt.Sprintf("accepted callback %s", callback))
		}
	}
}

func TestPlatformCallbackIsDeliveredOnlyToNativeListener(t *testing.T) {
	m, executable := newTestManager(t)
	command := testCommand()
	command.OAuthRedirectURI = "https://multica.example/callback"
	result := m.Handle(context.Background(), command, executable)
	if result.Status != "awaiting_authorization" || result.RedirectURI != command.OAuthRedirectURI {
		t.Fatalf("platform redirect not configured: %#v", result)
	}
	authorization, _ := url.Parse(result.AuthorizationURL)
	command.Action = "connect_callback"
	command.CallbackURL = result.RedirectURI + "?" + url.Values{"state": {authorization.Query().Get("state")}, "code": {"test-code"}}.Encode()
	result = m.Handle(context.Background(), command, executable)
	deadline := time.Now().Add(5 * time.Second)
	for result.Status == "awaiting_authorization" && time.Now().Before(deadline) {
		command.Action = "connect_poll"
		result = m.Handle(context.Background(), command, executable)
		time.Sleep(10 * time.Millisecond)
	}
	if result.Status != "connected" {
		t.Fatalf("platform callback did not reach loopback: %#v", result)
	}
}

func TestMultiplePluginLeasesPreserveEachOthersRefreshedCredentials(t *testing.T) {
	adapters["test-calendar"] = adapter{server: "test_calendar", endpoint: "https://calendar.example/mcp"}
	t.Cleanup(func() { delete(adapters, "test-calendar") })
	for _, order := range []string{"calendar-first", "figma-first"} {
		t.Run(order, func(t *testing.T) {
			m, _ := newTestManager(t)
			figma := testCommand()
			calendar := testCommand()
			calendar.PluginID = "test-calendar"
			calendar.AccountID = "30000000-0000-4000-8000-000000000002"
			seedLeaseAccount(t, m, figma, "figma-key", "figma-old")
			seedLeaseAccount(t, m, calendar, "calendar-key", "calendar-old")
			home := t.TempDir()
			unmanaged := map[string]any{"server_name": "unmanaged", "server_url": "https://other.example/mcp", "refresh_token": "other-current"}
			if err := writeJSON(filepath.Join(home, ".credentials.json"), map[string]any{"other-key": unmanaged}); err != nil {
				t.Fatal(err)
			}
			figmaLease, err := m.AcquireTask(context.Background(), testBinding(figma), TaskOptions{Home: home})
			if err != nil {
				t.Fatal(err)
			}
			calendarLease, err := m.AcquireTask(context.Background(), testBinding(calendar), TaskOptions{Home: home})
			if err != nil {
				_ = figmaLease.Close()
				t.Fatal(err)
			}
			refreshed := map[string]any{
				"figma-key":    leaseCredential(adapters["figma"], "figma-new"),
				"calendar-key": leaseCredential(adapters["test-calendar"], "calendar-new"),
				"other-key":    unmanaged,
			}
			if err := writeJSON(filepath.Join(home, ".credentials.json"), refreshed); err != nil {
				t.Fatal(err)
			}
			first, second := calendarLease, figmaLease
			remainingKey, remainingToken := "figma-key", "figma-new"
			if order == "figma-first" {
				first, second = figmaLease, calendarLease
				remainingKey, remainingToken = "calendar-key", "calendar-new"
			}
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}
			assertRefreshToken(t, filepath.Join(home, ".credentials.json"), remainingKey, remainingToken)
			if err := second.Close(); err != nil {
				t.Fatal(err)
			}
			figmaScope, _ := m.scope(figma)
			calendarScope, _ := m.scope(calendar)
			assertRefreshToken(t, filepath.Join(figmaScope, "home", ".credentials.json"), "figma-key", "figma-new")
			assertRefreshToken(t, filepath.Join(calendarScope, "home", ".credentials.json"), "calendar-key", "calendar-new")
			assertRefreshToken(t, filepath.Join(home, ".credentials.json"), "other-key", "other-current")
			var remaining map[string]json.RawMessage
			if err := readPrivateJSON(filepath.Join(home, ".credentials.json"), &remaining); err != nil || len(remaining) != 1 {
				t.Fatal("finished plugin entries were not scrubbed independently")
			}
			for _, scope := range []string{figmaScope, calendarScope} {
				if _, err := os.Stat(filepath.Join(scope, "active-task.json")); !os.IsNotExist(err) {
					t.Fatal("completed lease retained journal")
				}
			}
		})
	}
}

func TestLeaseWritebackFailureRetainsRecoveryJournal(t *testing.T) {
	m, executable := newTestManager(t)
	command := testCommand()
	seedLeaseAccount(t, m, command, "figma-key", "initial")
	lease, err := m.AcquireTask(context.Background(), testBinding(command), TaskOptions{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := m.scope(command)
	// Replacing the source directory with a file deterministically fails native
	// persistence, including in environments where tests run as root.
	if err := os.RemoveAll(filepath.Join(scope, "home")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scope, "home"), []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := lease.Close(); err == nil || err.Error() != "credential_writeback_required" {
		t.Fatalf("unexpected write-back result: %v", err)
	}
	if _, err := os.Stat(filepath.Join(scope, "active-task.json")); err != nil {
		t.Fatal("failed write-back cleared recovery journal")
	}
	command.Action = "catalog"
	if result := m.Handle(context.Background(), command, executable); result.ErrorCode != "credential_recovery_required" {
		t.Fatalf("failed write-back was not reported by catalog: %#v", result)
	}
	if _, err := m.AcquireTask(context.Background(), testBinding(command), TaskOptions{Home: t.TempDir()}); err == nil || err.Error() != "credential_recovery_required" {
		t.Fatalf("failed write-back allowed another task: %v", err)
	}
}

func leaseCredential(a adapter, refresh string) map[string]any {
	return map[string]any{"server_name": a.server, "server_url": a.endpoint, "access_token": "test-access", "refresh_token": refresh}
}

func seedLeaseAccount(t *testing.T, m *Manager, command protocol.AgentAppCommand, key, refresh string) {
	t.Helper()
	scope, err := m.scope(command)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(scope, "home"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(scope, "home", ".credentials.json"), map[string]any{key: leaseCredential(adapters[command.PluginID], refresh)}); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(scope, "catalog.json"), protocol.AgentAppResult{Status: "connected", Tools: []protocol.AgentAppTool{{Name: "whoami", Enabled: true}}}); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(scope, "grant.json"), grantMarker{GrantID: command.OperationID}); err != nil {
		t.Fatal(err)
	}
}

func assertRefreshToken(t *testing.T, path, key, expected string) {
	t.Helper()
	var store map[string]struct {
		Refresh string `json:"refresh_token"`
	}
	if err := readPrivateJSON(path, &store); err != nil {
		t.Fatal(err)
	}
	if store[key].Refresh != expected {
		t.Fatalf("credential %s did not preserve the latest refresh", key)
	}
}
