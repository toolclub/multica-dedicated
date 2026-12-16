// Package appsruntime manages native application authorization on an execution
// machine. Credentials never leave the agent/runtime/account-scoped directory.
package appsruntime

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/callbackurl"
	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type Config struct {
	Root         string
	LoginTimeout time.Duration
}

type adapter struct{ endpoint, server, authorizationHost, authorizationPath, issuer string }

var adapters = func() map[string]adapter {
	out := map[string]adapter{}
	for _, d := range appcatalog.DefaultRegistry().List() {
		out[d.ID] = adapter{endpoint: d.Endpoint, server: d.ID, authorizationHost: d.Authorization.Host, authorizationPath: d.Authorization.Path, issuer: d.Authorization.Issuer}
	}
	return out
}()

type Manager struct {
	root       string
	timeout    time.Duration
	mu         sync.Mutex
	operations map[string]*operation
	drivers    map[string]nativeAccountDriver
	closed     bool
}

type operation struct {
	mu                 sync.Mutex
	command            protocol.AgentAppCommand
	result             protocol.AgentAppResult
	authorizationState string
	redirect           *url.URL
	localCallback      *url.URL
	callbackUsed       bool
	callbackHash       [32]byte
	cancel             context.CancelFunc
	done               chan struct{}
	native             nativeAccountClient
}

func New(config Config) (*Manager, error) {
	if config.Root == "" {
		return nil, errors.New("agent application state directory is required")
	}
	root, err := filepath.Abs(config.Root)
	if err != nil {
		return nil, errors.New("invalid application state directory")
	}
	if err = os.MkdirAll(root, 0o700); err != nil {
		return nil, errors.New("application state directory is unavailable")
	}
	if err = os.Chmod(root, 0o700); err != nil {
		return nil, errors.New("application state directory is not private")
	}
	if config.LoginTimeout <= 0 || config.LoginTimeout > 5*time.Minute {
		config.LoginTimeout = 5 * time.Minute
	}
	return &Manager{root: root, timeout: config.LoginTimeout, operations: make(map[string]*operation), drivers: accountDrivers()}, nil
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	operations := make([]*operation, 0, len(m.operations))
	for _, op := range m.operations {
		op.cancel()
		operations = append(operations, op)
	}
	m.mu.Unlock()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for _, op := range operations {
		select {
		case <-op.done:
		case <-deadline.C:
			return
		}
	}
}

// Handle must be reached only after the host has checked current ownership and
// runtime identity. It never resolves a user-installed executable implicitly.
func (m *Manager) Handle(ctx context.Context, command protocol.AgentAppCommand, executable string) protocol.AgentAppResult {
	if !m.supportsProvider(commandAuthorizationProvider(command)) {
		return failed("unsupported_provider")
	}
	if command.Action == "connect_start" && commandAuthorizationProvider(command) == "codex" && command.Provider != "codex" {
		return failed("unsupported_authorization_provider")
	}
	if _, err := m.scope(command); err != nil {
		return failed("invalid_scope")
	}
	switch command.Action {
	case "connect_start":
		return m.connect(ctx, command, executable)
	case "connect_poll":
		op := m.operation(command)
		if op == nil {
			return protocol.AgentAppResult{Status: "expired", ErrorCode: "operation_expired"}
		}
		return op.snapshot()
	case "connect_callback":
		return m.callback(ctx, command)
	case "disconnect":
		return m.disconnect(ctx, command)
	case "catalog":
		return m.catalog(ctx, command, executable)
	default:
		return failed("unsupported_action")
	}
}

func failed(code string) protocol.AgentAppResult {
	return protocol.AgentAppResult{Status: "failed", ErrorCode: code}
}

func (m *Manager) scope(command protocol.AgentAppCommand) (string, error) {
	if _, ok := adapters[command.PluginID]; !ok || !m.supportsProvider(commandAuthorizationProvider(command)) {
		return "", errors.New("unsupported_application")
	}
	for _, id := range []string{command.AgentID, command.RuntimeID, commandAuthorizationRuntime(command), command.AccountID} {
		if _, err := util.ParseUUID(id); err != nil {
			return "", errors.New("invalid_scope")
		}
	}
	return filepath.Join(m.root, commandAuthorizationRuntime(command), commandAuthorizationProvider(command), command.AgentID, command.PluginID, command.AccountID), nil
}

func sameScope(a, b protocol.AgentAppCommand) bool {
	return a.AgentID == b.AgentID && a.RuntimeID == b.RuntimeID && a.Provider == b.Provider && commandAuthorizationProvider(a) == commandAuthorizationProvider(b) && commandAuthorizationRuntime(a) == commandAuthorizationRuntime(b) && a.PluginID == b.PluginID && a.AccountID == b.AccountID && a.OperationID == b.OperationID
}

func (m *Manager) operation(command protocol.AgentAppCommand) *operation {
	m.mu.Lock()
	defer m.mu.Unlock()
	op := m.operations[command.OperationID]
	if op == nil || !sameScope(op.command, command) {
		return nil
	}
	return op
}

func (op *operation) snapshot() protocol.AgentAppResult {
	op.mu.Lock()
	defer op.mu.Unlock()
	return cloneResult(op.result)
}
func cloneResult(result protocol.AgentAppResult) protocol.AgentAppResult {
	result.Tools = append([]protocol.AgentAppTool(nil), result.Tools...)
	for i := range result.Tools {
		result.Tools[i].InputSchema = append(json.RawMessage(nil), result.Tools[i].InputSchema...)
	}
	return result
}

func (op *operation) finish(result protocol.AgentAppResult) {
	op.mu.Lock()
	op.result = result
	op.mu.Unlock()
}

func (m *Manager) connect(ctx context.Context, command protocol.AgentAppCommand, executable string) protocol.AgentAppResult {
	if _, err := util.ParseUUID(command.OperationID); err != nil {
		return failed("invalid_operation")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return failed("runtime_stopped")
	}
	if op := m.operations[command.OperationID]; op != nil {
		m.mu.Unlock()
		if !sameScope(op.command, command) {
			return failed("invalid_operation")
		}
		return op.snapshot()
	}
	if len(m.operations) >= 128 {
		m.pruneOperations()
	}
	if len(m.operations) >= 128 {
		m.mu.Unlock()
		return failed("too_many_operations")
	}
	// A connection is an async operation; it must survive this heartbeat RPC.
	lifetime, cancel := context.WithTimeout(context.Background(), m.timeout)
	op := &operation{command: command, result: protocol.AgentAppResult{Status: "pending", ExpiresAt: time.Now().Add(m.timeout).UTC().Format(time.RFC3339)}, cancel: cancel, done: make(chan struct{})}
	m.operations[command.OperationID] = op
	m.mu.Unlock()
	ready := make(chan struct{})
	go func() { defer close(op.done); defer cancel(); m.runConnect(lifetime, op, executable, ready) }()
	// Slow provider discovery can continue while the browser polls the operation.
	wait := time.NewTimer(2 * time.Second)
	defer wait.Stop()
	select {
	case <-ready:
	case <-wait.C:
	case <-ctx.Done():
	}
	return op.snapshot()
}

// pruneOperations is called with m.mu held. Finished operations are not durable
// grants; the authoritative connection state is persisted by the host.
func (m *Manager) pruneOperations() {
	for id, op := range m.operations {
		select {
		case <-op.done:
			delete(m.operations, id)
		default:
		}
	}
}

func (m *Manager) runConnect(ctx context.Context, op *operation, executable string, ready chan struct{}) {
	provider := commandAuthorizationProvider(op.command)
	if provider != "codex" && provider != protocol.AgentAppManagedCodex {
		m.runDriverConnect(ctx, op, executable, ready)
		return
	}
	var once sync.Once
	notify := func() { once.Do(func() { close(ready) }) }
	defer notify()
	scope, _ := m.scope(op.command)
	lock, err := acquireScopeLock(ctx, scope, false)
	if err != nil {
		op.finish(protocol.AgentAppResult{Status: "busy", ErrorCode: "busy"})
		return
	}
	defer lock.Close()
	if err = rejectUnfinishedTask(scope); err != nil {
		op.finish(failed("credential_recovery_required"))
		return
	}
	// A pending reauthorization must not read, refresh or replace a previous
	// durable OAuth store. Its native process owns a fresh staging home.
	home := filepath.Join(scope, "operations", op.command.OperationID, "stage")
	if err = os.RemoveAll(home); err != nil {
		op.finish(failed("native_home_unavailable"))
		return
	}
	defer os.RemoveAll(home)
	localCallback, err := prepareNativeHome(home, adapters[op.command.PluginID], op.command.OAuthRedirectURI)
	if err != nil {
		op.finish(failed("native_configuration_failed"))
		return
	}
	start := startNative
	if provider == protocol.AgentAppManagedCodex {
		start = startIsolatedCodex
	}
	rpc, err := start(ctx, executable, home)
	if err != nil {
		op.finish(failed("native_start_failed"))
		return
	}
	defer rpc.Close()
	var login struct {
		URL string `json:"authorizationUrl"`
		ID  string `json:"loginId"`
	}
	params := map[string]any{"name": adapters[op.command.PluginID].server, "timeoutSecs": int(m.timeout.Seconds())}
	loginCtx, cancelLogin := context.WithTimeout(ctx, 20*time.Second)
	err = rpc.request(loginCtx, "mcpServer/oauth/login", params, &login)
	if err != nil && err.Error() == "native_request_failed" && loginCtx.Err() == nil {
		err = rpc.request(loginCtx, "mcpServer/oauth/login", params, &login)
	}
	cancelLogin()
	if err != nil {
		op.finish(failed(fixedError(err)))
		return
	}
	redirect, state, err := validateAuthorizationURL(login.URL, adapters[op.command.PluginID], op.command.OAuthRedirectURI)
	if err != nil {
		op.finish(failed("invalid_authorization_url"))
		return
	}
	op.mu.Lock()
	op.authorizationState = state
	op.redirect = redirect
	if localCallback == nil {
		localCallback = redirect
	} else {
		// Newer native clients append an opaque server ID to both callbacks.
		localCallback.Path = redirect.Path
	}
	op.localCallback = localCallback
	op.result.Status = "awaiting_authorization"
	op.result.AuthorizationURL = login.URL
	op.result.RedirectURI = redirect.String()
	op.mu.Unlock()
	notify()
	for {
		select {
		case notification := <-rpc.notifications:
			var completed struct {
				Name    string `json:"name"`
				LoginID string `json:"loginId"`
				Success bool   `json:"success"`
			}
			if json.Unmarshal(notification.Params, &completed) != nil || completed.Name != adapters[op.command.PluginID].server || (login.ID != "" && completed.LoginID != login.ID) {
				continue
			}
			if !completed.Success {
				op.finish(failed("authorization_rejected"))
				return
			}
			// Re-open after the native client commits its OAuth store so discovery
			// cannot reuse a pre-authorization connection cache.
			if rpc.Close() != nil {
				op.finish(failed("native_process_cleanup_failed"))
				return
			}
			catalogRPC, err := start(ctx, executable, home)
			if err != nil {
				op.finish(failed("tool_sync_failed"))
				return
			}
			defer catalogRPC.Close()
			result, err := readCatalog(ctx, catalogRPC, adapters[op.command.PluginID])
			if err != nil {
				op.finish(failed("tool_sync_failed"))
				return
			}
			if _, err = readCredentialEntries(filepath.Join(home, ".credentials.json"), adapters[op.command.PluginID]); err != nil {
				op.finish(failed("native_credentials_unavailable"))
				return
			}
			if catalogRPC.Close() != nil {
				op.finish(failed("native_process_cleanup_failed"))
				return
			}
			if err = ctx.Err(); err != nil {
				op.finish(protocol.AgentAppResult{Status: "expired", ErrorCode: "authorization_expired"})
				return
			}
			result.GrantID = op.command.OperationID
			if err = commitGrant(scope, op.command.OperationID, home, adapters[op.command.PluginID], result); err != nil {
				op.finish(failed(fixedError(err)))
				return
			}
			completePublishedGrant(ctx, scope, op, result)
			return
		case <-ctx.Done():
			op.finish(protocol.AgentAppResult{Status: "expired", ErrorCode: "authorization_expired"})
			return
		case <-rpc.done:
			if ctx.Err() != nil {
				op.finish(protocol.AgentAppResult{Status: "expired", ErrorCode: "authorization_expired"})
				return
			}
			op.finish(failed("native_process_exited"))
			return
		}
	}
}

func validateAuthorizationURL(raw string, a adapter, expectedRedirect string) (*url.URL, string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host != a.authorizationHost || parsed.Path != a.authorizationPath || parsed.User != nil || parsed.Fragment != "" {
		return nil, "", errors.New("invalid authorization URL")
	}
	query := parsed.Query()
	state := query.Get("state")
	if len(state) < 16 || len(state) > 512 || query.Get("client_id") == "" || query.Get("resource") != a.endpoint {
		return nil, "", errors.New("invalid authorization scope")
	}
	callback, err := url.Parse(query.Get("redirect_uri"))
	if expectedRedirect != "" {
		if validatePlatformRedirect(expectedRedirect) != nil || err != nil || !callbackurl.Matches(callback.String(), expectedRedirect) {
			return nil, "", errors.New("invalid platform callback")
		}
		return callback, state, nil
	}
	if err != nil || callback.Scheme != "http" || callback.User != nil || callback.RawQuery != "" || callback.Fragment != "" || callback.Port() == "" || (callback.Hostname() != "127.0.0.1" && callback.Hostname() != "::1" && callback.Hostname() != "localhost") {
		return nil, "", errors.New("invalid native callback")
	}
	port, err := strconv.Atoi(callback.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, "", errors.New("invalid native callback")
	}
	return callback, state, nil
}

func (m *Manager) callback(ctx context.Context, command protocol.AgentAppCommand) protocol.AgentAppResult {
	op := m.operation(command)
	if op == nil {
		return protocol.AgentAppResult{Status: "expired", ErrorCode: "operation_expired"}
	}
	if len(command.CallbackURL) > 16<<10 {
		return failed("invalid_callback")
	}
	callback, err := url.Parse(command.CallbackURL)
	canonicalCallback := command.CallbackURL
	if err == nil {
		canonical := *callback
		canonical.RawQuery = callback.Query().Encode()
		canonicalCallback = canonical.String()
	}
	digest := sha256.Sum256([]byte(canonicalCallback))
	op.mu.Lock()
	if op.callbackUsed && subtle.ConstantTimeCompare(digest[:], op.callbackHash[:]) == 1 && op.result.Status != "awaiting_authorization" {
		result := cloneResult(op.result)
		op.mu.Unlock()
		return result
	}
	if err != nil || op.result.Status != "awaiting_authorization" || op.redirect == nil || (op.callbackUsed && subtle.ConstantTimeCompare(digest[:], op.callbackHash[:]) != 1) || callback.Scheme != op.redirect.Scheme || callback.Host != op.redirect.Host || callback.Path != op.redirect.Path || callback.User != nil || callback.Fragment != "" || subtle.ConstantTimeCompare([]byte(callback.Query().Get("state")), []byte(op.authorizationState)) != 1 || (callback.Query().Get("code") == "" && callback.Query().Get("error") == "") {
		op.mu.Unlock()
		return failed("invalid_callback")
	}
	if issuer := callback.Query().Get("iss"); issuer != "" && issuer != adapters[command.PluginID].issuer {
		op.mu.Unlock()
		return failed("invalid_callback")
	}
	op.callbackUsed = true
	op.callbackHash = digest
	if callback.Query().Get("error") != "" {
		op.result = failed("authorization_denied")
		result := cloneResult(op.result)
		op.mu.Unlock()
		op.cancel()
		return result
	}
	native := op.native
	op.mu.Unlock()
	if native != nil {
		if err := native.CompleteLogin(ctx, command.CallbackURL); err != nil {
			// Delivery can time out after the native client accepted the code.
			// Keep polling its original operation instead of losing a later grant.
			return op.snapshot()
		}
		select {
		case <-op.done:
			return op.snapshot()
		case <-ctx.Done():
			return op.snapshot()
		case <-time.After(500 * time.Millisecond):
			return op.snapshot()
		}
	}
	// The provider/token exchange keeps the original platform redirect URI.
	// Only this local HTTP delivery is rewritten to the native listener.
	delivery := *op.localCallback
	delivery.RawQuery = callback.RawQuery
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, delivery.String(), nil)
	if err != nil {
		return failed("invalid_callback")
	}
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("callback redirect denied") }}
	response, err := client.Do(request)
	if err != nil {
		return op.snapshot()
	}
	_ = response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return op.snapshot()
	}
	select {
	case <-op.done:
		return op.snapshot()
	case <-ctx.Done():
		return op.snapshot()
	case <-time.After(500 * time.Millisecond):
		return op.snapshot()
	}
}

func (m *Manager) disconnect(ctx context.Context, command protocol.AgentAppCommand) protocol.AgentAppResult {
	if command.OperationID != "" {
		if _, err := util.ParseUUID(command.OperationID); err != nil {
			return failed("invalid_operation")
		}
	}
	m.mu.Lock()
	var cancelled []*operation
	for _, op := range m.operations {
		if op.command.AgentID == command.AgentID && commandAuthorizationRuntime(op.command) == commandAuthorizationRuntime(command) && commandAuthorizationProvider(op.command) == commandAuthorizationProvider(command) && op.command.PluginID == command.PluginID && op.command.AccountID == command.AccountID && (command.OperationID == "" || op.command.OperationID == command.OperationID) {
			op.cancel()
			cancelled = append(cancelled, op)
		}
	}
	m.mu.Unlock()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for _, op := range cancelled {
		select {
		case <-op.done:
		case <-ctx.Done():
			return protocol.AgentAppResult{Status: "busy", ErrorCode: "busy"}
		case <-deadline.C:
			return protocol.AgentAppResult{Status: "busy", ErrorCode: "busy"}
		}
	}
	scope, _ := m.scope(command)
	lock, err := acquireScopeLock(ctx, scope, false)
	if err != nil {
		return protocol.AgentAppResult{Status: "busy", ErrorCode: "busy"}
	}
	defer lock.Close()
	if command.OperationID != "" {
		var marker grantMarker
		if err = readPrivateJSON(filepath.Join(scope, "grant.json"), &marker); err != nil {
			if os.IsNotExist(err) {
				return protocol.AgentAppResult{Status: "disconnected"}
			}
			return failed("credential_recovery_required")
		}
		if marker.OperationID != command.OperationID {
			return protocol.AgentAppResult{Status: "disconnected"}
		}
		if err = rejectUnfinishedTask(scope); err != nil {
			return failed("credential_recovery_required")
		}
		if err = compensateGrant(scope, command.OperationID); err != nil {
			return failed(fixedError(err))
		}
		for _, op := range cancelled {
			op.finish(protocol.AgentAppResult{Status: "cancelled"})
		}
		return protocol.AgentAppResult{Status: "disconnected"}
	}
	if err = rejectUnfinishedTask(scope); err != nil {
		return failed("credential_recovery_required")
	}
	if err = os.RemoveAll(filepath.Join(scope, "home")); err != nil {
		return failed("disconnect_failed")
	}
	for _, name := range []string{"catalog.json", "grant.json"} {
		if err = os.Remove(filepath.Join(scope, name)); err != nil && !os.IsNotExist(err) {
			return failed("disconnect_failed")
		}
	}
	if err = os.RemoveAll(filepath.Join(scope, "operations")); err != nil {
		return failed("disconnect_failed")
	}
	for _, op := range cancelled {
		op.finish(protocol.AgentAppResult{Status: "cancelled"})
	}
	return protocol.AgentAppResult{Status: "disconnected"}
}

func (m *Manager) catalog(ctx context.Context, command protocol.AgentAppCommand, executable string) protocol.AgentAppResult {
	if commandAuthorizationProvider(command) != "codex" {
		return m.driverCatalog(ctx, command, executable)
	}
	scope, _ := m.scope(command)
	lock, err := acquireScopeLock(ctx, scope, false)
	if err != nil {
		return protocol.AgentAppResult{Status: "busy", ErrorCode: "busy"}
	}
	defer lock.Close()
	if err = rejectUnfinishedTask(scope); err != nil {
		return failed("credential_recovery_required")
	}
	a := adapters[command.PluginID]
	home := filepath.Join(scope, "home")
	if _, err = readCredentialEntries(filepath.Join(home, ".credentials.json"), a); err != nil {
		return failed("reauthorization_required")
	}
	rpc, err := startNative(ctx, executable, home)
	if err != nil {
		return failed("native_start_failed")
	}
	defer func() {
		if rpc.Close() != nil {
			_ = writeJSON(filepath.Join(scope, "active-task.json"), activeTask{Home: home})
		}
	}()
	result, err := readCatalog(ctx, rpc, a)
	if err != nil {
		return failed(fixedError(err))
	}
	if rpc.Close() != nil {
		return failed("credential_recovery_required")
	}
	result.GrantID, err = readGrantID(scope)
	if err != nil {
		return failed("credential_recovery_required")
	}
	if err = writeJSON(filepath.Join(scope, "catalog.json"), result); err != nil {
		return failed("catalog_save_failed")
	}
	return result
}

func readCatalog(ctx context.Context, rpc *nativeRPC, a adapter) (protocol.AgentAppResult, error) {
	deadline := time.Now().Add(15 * time.Second)
	lastAuth := ""
	for {
		var page struct {
			Data []struct {
				Name  string `json:"name"`
				Auth  string `json:"authStatus"`
				Tools map[string]struct {
					Name        string          `json:"name"`
					Description string          `json:"description"`
					InputSchema json.RawMessage `json:"inputSchema"`
				} `json:"tools"`
				Resources []json.RawMessage `json:"resources"`
			} `json:"data"`
			Next *string `json:"nextCursor"`
		}
		if err := rpc.request(ctx, "mcpServerStatus/list", map[string]any{"limit": 100}, &page); err != nil {
			return protocol.AgentAppResult{}, err
		}
		for _, server := range page.Data {
			if server.Name != a.server {
				continue
			}
			lastAuth = server.Auth
			if server.Auth != "oAuth" || len(server.Tools) == 0 {
				continue
			}
			if len(server.Tools) > 512 {
				return protocol.AgentAppResult{}, errors.New("catalog_limit_exceeded")
			}
			result := protocol.AgentAppResult{Status: "connected", AccountName: "default", ResourceCount: len(server.Resources), Tools: make([]protocol.AgentAppTool, 0, len(server.Tools))}
			for key, tool := range server.Tools {
				if len(key) > 128 || len(tool.Description) > 16<<10 || len(tool.InputSchema) > 256<<10 {
					return protocol.AgentAppResult{}, errors.New("catalog_limit_exceeded")
				}
				result.Tools = append(result.Tools, protocol.AgentAppTool{Name: key, Description: tool.Description, InputSchema: tool.InputSchema, Enabled: true})
			}
			sort.Slice(result.Tools, func(i, j int) bool { return result.Tools[i].Name < result.Tools[j].Name })
			return result, nil
		}
		if time.Now().After(deadline) {
			if lastAuth == "notLoggedIn" {
				return protocol.AgentAppResult{}, errors.New("reauthorization_required")
			}
			return protocol.AgentAppResult{}, errors.New("tool_sync_failed")
		}
		select {
		case <-ctx.Done():
			return protocol.AgentAppResult{}, errors.New("tool_sync_failed")
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func prepareNativeHome(home string, a adapter, publicRedirect string) (*url.URL, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	content := "mcp_oauth_credentials_store = \"file\"\n"
	var callback *url.URL
	if publicRedirect != "" {
		if err := validatePlatformRedirect(publicRedirect); err != nil {
			return nil, err
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		callback = &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), Path: "/callback"}
		content += fmt.Sprintf("mcp_oauth_callback_url = %q\nmcp_oauth_callback_port = %d\n", publicRedirect, port)
	}
	content += fmt.Sprintf("[mcp_servers.%s]\nurl = %q\n", a.server, a.endpoint)
	return callback, atomicWrite(filepath.Join(home, "config.toml"), []byte(content))
}

func validatePlatformRedirect(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "/callback" {
		return errors.New("invalid platform callback")
	}
	loopback := parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "::1" || parsed.Hostname() == "localhost"
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && loopback) {
		return errors.New("invalid platform callback")
	}
	return nil
}

func writeJSON(path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return atomicWrite(path, raw)
}

func atomicWrite(path string, raw []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".agent-app-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if err = file.Chmod(0o600); err == nil {
		_, err = file.Write(raw)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, path)
}

// Context uses only explicit values; paths are never accepted from the server.
func bindingCommand(binding protocol.AgentAppTaskBinding) protocol.AgentAppCommand {
	return protocol.AgentAppCommand{PluginID: binding.PluginID, AgentID: binding.AgentID, RuntimeID: binding.RuntimeID, Provider: binding.Provider, AuthorizationProvider: binding.AuthorizationProvider, AuthorizationRuntimeID: binding.AuthorizationRuntimeID, AccountID: binding.AccountID}
}

func fixedError(err error) string {
	if err == nil {
		return ""
	}
	code := err.Error()
	if strings.ContainsAny(code, " /:\n") {
		return "application_unavailable"
	}
	return code
}
