package appsruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

type accountTestDriver struct {
	mu          sync.Mutex
	clients     []*accountTestClient
	executables []string
	autoAuth    bool
	closeHook   func()
}

type accountTestClient struct {
	mu        sync.Mutex
	authed    bool
	closed    bool
	calls     []string
	closeHook func()
}

func (d *accountTestDriver) Open(_ context.Context, executable, dir string, _ adapter, credentials json.RawMessage) (nativeAccountClient, error) {
	client := &accountTestClient{authed: len(credentials) != 0 || d.autoAuth, closeHook: d.closeHook}
	d.mu.Lock()
	d.clients = append(d.clients, client)
	d.executables = append(d.executables, executable)
	d.mu.Unlock()
	return client, nil
}

func TestManagedAuthorizerServesIndependentExecutorAndScopeReuse(t *testing.T) {
	for _, executor := range []string{"pi", "codex", "future-executor"} {
		t.Run(executor, func(t *testing.T) {
			manager, err := New(Config{Root: t.TempDir(), LoginTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer manager.Close()
			driver := &accountTestDriver{autoAuth: true}
			manager.drivers["claude"] = driver
			command := testCommand()
			command.Provider = executor
			command.AuthorizationProvider = "claude"
			const helper = "/test/native-claude-connector"
			result := manager.Handle(context.Background(), command, helper)
			if result.Status != "awaiting_authorization" {
				t.Fatalf("managed authorization was routed to executor: %#v", result)
			}
			select {
			case <-manager.operation(command).done:
			case <-time.After(3 * time.Second):
				t.Fatal("managed grant did not finish")
			}
			if result = manager.operation(command).snapshot(); result.Status != "connected" {
				t.Fatalf("managed grant not committed: %#v", result)
			}
			scope, _ := manager.scope(command)
			if scope != filepath.Join(manager.root, command.RuntimeID, "claude", command.AgentID, command.PluginID, command.AccountID) {
				t.Fatal("grant namespace used executor instead of authorizer")
			}
			binding := testBinding(command)
			modelHome := t.TempDir()
			lease, err := manager.AcquireTask(context.Background(), binding, TaskOptions{Home: modelHome, Executable: helper})
			if err != nil {
				t.Fatal(err)
			}
			if lease.BridgeURL == "" || lease.BridgeURL != nativeBrokerURL(t, lease.MCPConfig) {
				t.Fatal("managed connector did not expose a task bridge")
			}
			if _, err := os.Stat(filepath.Join(modelHome, ".credentials.json")); !os.IsNotExist(err) {
				t.Fatal("model received native connector credentials")
			}
			if call := callTestBroker(t, lease.BridgeURL, "tools/call", `{"name":"whoami","arguments":{}}`); len(call["result"]) == 0 {
				t.Fatal("managed bridge did not call authorized tool")
			}
			if err = lease.Close(); err != nil {
				t.Fatal(err)
			}
			// The original execution fence stays with the new runtime while the
			// explicitly selected authorization namespace stays where it was.
			reused := binding
			reused.Provider = "another-executor"
			reused.RuntimeID = "20000000-0000-4000-8000-000000000002"
			reused.AuthorizationRuntimeID = binding.RuntimeID
			lease, err = manager.AcquireTask(context.Background(), reused, TaskOptions{Executable: helper})
			if err != nil {
				t.Fatalf("explicit same-Agent authorization scope reuse failed: %v", err)
			}
			if err = lease.Close(); err != nil {
				t.Fatal(err)
			}
			for _, mutate := range []func(*protocol.AgentAppTaskBinding){
				func(b *protocol.AgentAppTaskBinding) { b.AuthorizationRuntimeID = "" },
				func(b *protocol.AgentAppTaskBinding) { b.AgentID = "10000000-0000-4000-8000-000000000002" },
				func(b *protocol.AgentAppTaskBinding) { b.AuthorizationProvider = "pi" },
			} {
				forged := reused
				mutate(&forged)
				if _, err := manager.AcquireTask(context.Background(), forged, TaskOptions{Executable: helper}); err == nil {
					t.Fatal("authorization scope was implicitly borrowed or native Pi DCR was admitted")
				}
			}
			driver.mu.Lock()
			defer driver.mu.Unlock()
			for _, path := range driver.executables {
				if path != helper {
					t.Fatal("model executable was used as native authorizer")
				}
			}
		})
	}
}

func TestManagedCallbackCannotChangeExecutionOrAuthorizer(t *testing.T) {
	manager, err := New(Config{Root: t.TempDir(), LoginTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	manager.drivers["claude"] = &accountTestDriver{}
	manager.drivers["opencode"] = &accountTestDriver{}
	command := testCommand()
	command.Provider = "pi"
	command.AuthorizationProvider = "claude"
	if result := manager.Handle(context.Background(), command, "/test/native-claude"); result.Status != "awaiting_authorization" {
		t.Fatalf("managed login failed: %#v", result)
	}
	for _, mutate := range []func(*protocol.AgentAppCommand){
		func(c *protocol.AgentAppCommand) { c.Provider = "codex" },
		func(c *protocol.AgentAppCommand) { c.RuntimeID = "20000000-0000-4000-8000-000000000002" },
		func(c *protocol.AgentAppCommand) { c.AuthorizationRuntimeID = "20000000-0000-4000-8000-000000000002" },
		func(c *protocol.AgentAppCommand) { c.AuthorizationProvider = "opencode" },
	} {
		forged := command
		forged.Action = "connect_poll"
		mutate(&forged)
		if result := manager.Handle(context.Background(), forged, "/test/native-claude"); result.ErrorCode != "operation_expired" || result.AuthorizationURL != "" {
			t.Fatalf("pending authorization escaped captured context: %#v", result)
		}
	}
}
func (c *accountTestClient) Login(_ context.Context, redirect string) (nativeLogin, error) {
	if redirect == "" {
		redirect = "http://127.0.0.1:12345/callback"
	}
	query := url.Values{"state": {"account-test-01234567890123456789"}, "client_id": {"test-native-client"}, "resource": {adapters["figma"].endpoint}, "redirect_uri": {redirect}}
	return nativeLogin{AuthorizationURL: "https://www.figma.com/oauth/mcp?" + query.Encode()}, nil
}
func (c *accountTestClient) CompleteLogin(context.Context, string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.authed = true
	return nil
}
func (c *accountTestClient) Catalog(context.Context) (protocol.AgentAppResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.authed {
		return protocol.AgentAppResult{}, errors.New("authorization_required")
	}
	return protocol.AgentAppResult{Status: "connected", Tools: []protocol.AgentAppTool{
		{Name: "whoami", Description: "Read the current account", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "write_canvas", Description: "Write a design", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}}, nil
}
func (c *accountTestClient) CallTool(_ context.Context, name string, _ json.RawMessage) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, name)
	return json.RawMessage(`{"content":[{"type":"text","text":"verified"}]}`), nil
}
func (c *accountTestClient) Credentials() (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.authed {
		return nil, errors.New("authorization_required")
	}
	if c.closed {
		return json.RawMessage(`{"native_token":"final-rotated-token"}`), nil
	}
	return json.RawMessage(`{"native_token":"initial-token"}`), nil
}
func (c *accountTestClient) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed && c.closeHook != nil {
		c.closeHook()
	}
	c.closed = true
}

func nativeBrokerURL(t *testing.T, config json.RawMessage) string {
	t.Helper()
	var document struct {
		Servers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(config, &document); err != nil {
		t.Fatal(err)
	}
	return document.Servers["figma"].URL
}

func callTestBroker(t *testing.T, endpoint, method, params string) map[string]json.RawMessage {
	t.Helper()
	raw := `{"jsonrpc":"2.0","id":1,"method":` + strconvQuote(method) + `,"params":` + params + `}`
	response, err := http.Post(endpoint, "application/json", strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var value map[string]json.RawMessage
	if err = json.NewDecoder(response.Body).Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func strconvQuote(value string) string { raw, _ := json.Marshal(value); return string(raw) }

func TestNativeDriverAuthorizationGrantAndTaskIsolation(t *testing.T) {
	for _, provider := range []string{"claude", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			manager, err := New(Config{Root: t.TempDir(), LoginTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer manager.Close()
			driver := &accountTestDriver{}
			manager.drivers[provider] = driver
			command := testCommand()
			command.Provider = provider
			result := manager.Handle(context.Background(), command, "/test/native")
			if result.Status != "awaiting_authorization" {
				t.Fatalf("login status=%s code=%s", result.Status, result.ErrorCode)
			}
			parsed, _ := url.Parse(result.AuthorizationURL)
			callback := parsed.Query().Get("redirect_uri") + "?code=test&state=" + url.QueryEscape(parsed.Query().Get("state"))
			command.Action, command.CallbackURL = "connect_callback", callback
			_ = manager.Handle(context.Background(), command, "/test/native")
			command.Action = "connect_poll"
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				result = manager.Handle(context.Background(), command, "/test/native")
				if result.Status == "connected" {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if result.Status != "connected" || result.GrantID != command.OperationID {
				t.Fatalf("native grant was not committed: %+v", result)
			}
			scope, _ := manager.scope(command)
			bad := testBinding(command)
			bad.GrantID = "stale-grant"
			if _, err := manager.AcquireTask(context.Background(), bad, TaskOptions{Executable: "/test/native"}); err == nil || err.Error() != "grant_changed" {
				t.Fatalf("stale native grant accepted: %v", err)
			}
			home := t.TempDir()
			lease, err := manager.AcquireTask(context.Background(), testBinding(command), TaskOptions{Home: home, Executable: "/test/native"})
			if err != nil {
				t.Fatal(err)
			}
			endpoint := nativeBrokerURL(t, lease.MCPConfig)
			listed := callTestBroker(t, endpoint, "tools/list", `{}`)
			if !strings.Contains(string(listed["result"]), "whoami") || strings.Contains(string(listed["result"]), "write_canvas") {
				t.Fatalf("broker exposed unselected tools: %s", listed["result"])
			}
			denied := callTestBroker(t, endpoint, "tools/call", `{"name":"write_canvas","arguments":{}}`)
			if len(denied["error"]) == 0 {
				t.Fatal("broker executed an unselected write tool")
			}
			allowed := callTestBroker(t, endpoint, "tools/call", `{"name":"whoami","arguments":{}}`)
			if len(allowed["error"]) != 0 {
				t.Fatal("broker rejected selected read tool")
			}
			if err := lease.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := http.Post(endpoint, "application/json", strings.NewReader(`{}`)); err == nil {
				t.Fatal("task capability survived lease close")
			}
			if err := filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				raw, err := os.ReadFile(path)
				if strings.Contains(string(raw), "token") {
					t.Error("model task received native OAuth state")
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			raw, _ := readPrivateFile(filepath.Join(scope, "home", ".credentials.json"))
			if !strings.Contains(string(raw), "final-rotated-token") {
				t.Fatal("final native refresh was not persisted")
			}
			if _, err := os.Stat(filepath.Join(scope, "active-task.json")); !os.IsNotExist(err) {
				t.Fatal("successful native cleanup left a journal")
			}
			driver.mu.Lock()
			last := driver.clients[len(driver.clients)-1]
			driver.mu.Unlock()
			last.mu.Lock()
			defer last.mu.Unlock()
			if len(last.calls) != 1 || last.calls[0] != "whoami" {
				t.Fatalf("native calls escaped selection: %v", last.calls)
			}
		})
	}
}

func TestNativeBrokerEmptySelectionAndUnknownMethods(t *testing.T) {
	client := &accountTestClient{authed: true}
	catalog, _ := client.Catalog(context.Background())
	config, stop, err := serveNativeAccountTools(context.Background(), "figma", catalog.Tools, nil, client)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	endpoint := nativeBrokerURL(t, config)
	listed := callTestBroker(t, endpoint, "tools/list", `{}`)
	if string(listed["result"]) != `{"tools":[]}` {
		t.Fatalf("empty selection was widened: %s", listed["result"])
	}
	for _, method := range []string{"tools/call", "resources/read", "sampling/createMessage"} {
		result := callTestBroker(t, endpoint, method, `{"name":"whoami"}`)
		if len(result["error"]) == 0 {
			t.Fatalf("unavailable method accepted: %s", method)
		}
	}
	response, err := http.Post(endpoint+"/wrong", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatal("unscoped endpoint accepted")
	}
}

func TestNativeAuthorizationCancellationDuringCloseCannotPublish(t *testing.T) {
	manager, err := New(Config{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.drivers["claude"] = &accountTestDriver{autoAuth: true, closeHook: cancel}
	command := testCommand()
	command.Provider = "claude"
	op := &operation{command: command}
	manager.runDriverConnect(ctx, op, "/test/native", make(chan struct{}))
	if result := op.snapshot(); result.Status != "expired" {
		t.Fatalf("cancellation during native close was ignored: %+v", result)
	}
	scope, _ := manager.scope(command)
	if _, err := os.Stat(filepath.Join(scope, "grant.json")); !os.IsNotExist(err) {
		t.Fatal("cancelled native authorization published a durable grant")
	}
}

func TestPublishedGrantCancellationRestoresPreviousAuthorization(t *testing.T) {
	manager, err := New(Config{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	command := testCommand()
	scope, _ := manager.scope(command)
	old := command.OperationID
	oldCredentials := json.RawMessage(`{"native_token":"old-grant"}`)
	if err := publishGrant(scope, old, oldCredentials, protocol.AgentAppResult{Status: "connected", GrantID: old}, nil); err != nil {
		t.Fatal(err)
	}
	command.OperationID = "40000000-0000-4000-8000-000000000002"
	result := protocol.AgentAppResult{Status: "connected", GrantID: command.OperationID}
	if err := publishGrant(scope, command.OperationID, json.RawMessage(`{"native_token":"new-grant"}`), result, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	op := &operation{command: command}
	completePublishedGrant(ctx, scope, op, result)
	if op.snapshot().Status != "expired" {
		t.Fatal("cancelled publication reported connected")
	}
	if grant, err := readGrantID(scope); err != nil || grant != old {
		t.Fatalf("previous authorization was not restored: %s %v", grant, err)
	}
	raw, err := readPrivateFile(filepath.Join(scope, "home", ".credentials.json"))
	if err != nil || string(raw) != string(oldCredentials) {
		t.Fatal("cancelled grant replaced the previous credential store")
	}
}
