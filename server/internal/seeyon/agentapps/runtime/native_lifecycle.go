package appsruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (m *Manager) supportsProvider(provider string) bool {
	return provider == "codex" || m.drivers[provider] != nil
}

func validCredentialDocument(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > 1<<20 || !json.Valid(raw) {
		return false
	}
	var value map[string]json.RawMessage
	return json.Unmarshal(raw, &value) == nil && len(value) > 0
}

func (m *Manager) runDriverConnect(ctx context.Context, op *operation, executable string, ready chan struct{}) {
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
	if rejectUnfinishedTask(scope) != nil {
		op.finish(failed("credential_recovery_required"))
		return
	}
	dir := filepath.Join(scope, "operations", op.command.OperationID, "stage")
	if os.MkdirAll(dir, 0o700) != nil {
		op.finish(failed("native_home_unavailable"))
		return
	}
	defer os.RemoveAll(dir)
	client, err := m.drivers[commandAuthorizationProvider(op.command)].Open(ctx, executable, dir, adapters[op.command.PluginID], nil)
	if err != nil {
		op.finish(failed("native_start_failed"))
		return
	}
	defer client.Close()
	login, err := client.Login(ctx, op.command.OAuthRedirectURI)
	if err != nil {
		op.finish(failed("authorization_unavailable"))
		return
	}
	redirect, state, err := validateAuthorizationURL(login.AuthorizationURL, adapters[op.command.PluginID], op.command.OAuthRedirectURI)
	if err != nil {
		op.finish(failed("invalid_authorization_url"))
		return
	}
	op.mu.Lock()
	op.native = client
	op.authorizationState = state
	op.redirect = redirect
	op.result.Status = "awaiting_authorization"
	op.result.AuthorizationURL = login.AuthorizationURL
	op.result.RedirectURI = redirect.String()
	op.mu.Unlock()
	notify()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			op.finish(protocol.AgentAppResult{Status: "expired", ErrorCode: "authorization_expired"})
			return
		case <-ticker.C:
			result, catalogErr := client.Catalog(ctx)
			if catalogErr != nil || result.Status != "connected" {
				continue
			}
			if ctx.Err() != nil {
				op.finish(protocol.AgentAppResult{Status: "expired", ErrorCode: "authorization_expired"})
				return
			}
			client.Close()
			credentials, credentialErr := client.Credentials()
			if credentialErr != nil || !validCredentialDocument(credentials) {
				op.finish(failed("native_credentials_unavailable"))
				return
			}
			if ctx.Err() != nil {
				op.finish(protocol.AgentAppResult{Status: "expired", ErrorCode: "authorization_expired"})
				return
			}
			result.GrantID = op.command.OperationID
			if err = publishGrant(scope, op.command.OperationID, credentials, result, nil); err != nil {
				op.finish(failed(fixedError(err)))
				return
			}
			completePublishedGrant(ctx, scope, op, result)
			return
		}
	}
}

// Cancellation can arrive while the native process closes or during atomic
// publication. Compensate under the same account lock before releasing it.
func completePublishedGrant(ctx context.Context, scope string, op *operation, result protocol.AgentAppResult) {
	if ctx.Err() != nil {
		if compensateGrant(scope, op.command.OperationID) != nil {
			op.finish(failed("credential_recovery_required"))
			return
		}
		op.finish(protocol.AgentAppResult{Status: "expired", ErrorCode: "authorization_expired"})
		return
	}
	op.finish(result)
}

// A native lease keeps refresh writers in private account state. The model CLI
// receives only a task-lifetime loopback MCP capability, never the OAuth store.
type nativeAccountLease struct {
	client     nativeAccountClient
	scope, dir string
	lock       *scopeLock
	once       sync.Once
	closeError error
	stopBroker func()
}

func (m *Manager) openDriverLease(ctx, lifetime context.Context, command protocol.AgentAppCommand, executable string, wait bool, expectedGrant *string) (*nativeAccountLease, error) {
	if m.drivers[commandAuthorizationProvider(command)] == nil {
		return nil, errors.New("unsupported_provider")
	}
	scope, err := m.scope(command)
	if err != nil {
		return nil, errors.New("invalid_scope")
	}
	lock, err := acquireScopeLock(ctx, scope, wait)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			lock.Close()
		}
	}()
	if err = rejectUnfinishedTask(scope); err != nil {
		return nil, err
	}
	grant, err := readGrantID(scope)
	if err != nil {
		return nil, err
	}
	if grant == "" {
		return nil, errors.New("reauthorization_required")
	}
	if expectedGrant != nil && grant != *expectedGrant {
		return nil, errors.New("grant_changed")
	}
	credentials, err := readPrivateFile(filepath.Join(scope, "home", ".credentials.json"))
	if err != nil || !validCredentialDocument(credentials) {
		return nil, errors.New("reauthorization_required")
	}
	dir := filepath.Join(scope, "leases", rand.Text())
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return nil, errors.New("native_home_unavailable")
	}
	if err = writeJSON(filepath.Join(scope, "active-task.json"), activeTask{Home: dir}); err != nil {
		_ = os.RemoveAll(dir)
		return nil, errors.New("task_journal_unavailable")
	}
	client, err := m.drivers[commandAuthorizationProvider(command)].Open(lifetime, executable, dir, adapters[command.PluginID], credentials)
	if err != nil {
		// The helper may have rotated a refresh token before failing startup.
		// Keep its journal and files rather than reuse a potentially stale grant.
		return nil, errors.New("credential_recovery_required")
	}
	ok = true
	return &nativeAccountLease{client: client, scope: scope, dir: dir, lock: lock}, nil
}

func (lease *nativeAccountLease) Close() error {
	lease.once.Do(func() {
		defer lease.lock.Close()
		if lease.stopBroker != nil {
			lease.stopBroker()
		}
		lease.client.Close()
		credentials, err := lease.client.Credentials()
		if err != nil || !validCredentialDocument(credentials) {
			lease.closeError = errors.New("credential_writeback_required")
			return
		}
		if err = atomicWrite(filepath.Join(lease.scope, "home", ".credentials.json"), credentials); err != nil {
			lease.closeError = errors.New("credential_writeback_required")
			return
		}
		if err = os.RemoveAll(lease.dir); err != nil {
			lease.closeError = errors.New("task_credentials_cleanup_failed")
			return
		}
		if err = os.Remove(filepath.Join(lease.scope, "active-task.json")); err != nil {
			lease.closeError = errors.New("credential_writeback_required")
		}
	})
	return lease.closeError
}

func (m *Manager) driverCatalog(ctx context.Context, command protocol.AgentAppCommand, executable string) protocol.AgentAppResult {
	lease, err := m.openDriverLease(ctx, ctx, command, executable, false, nil)
	if err != nil {
		if errors.Is(err, ErrAccountBusy) {
			return protocol.AgentAppResult{Status: "busy", ErrorCode: "busy"}
		}
		return failed(fixedError(err))
	}
	result, catalogErr := lease.client.Catalog(ctx)
	if catalogErr == nil && result.Status == "connected" {
		result.GrantID, catalogErr = readGrantID(lease.scope)
		if catalogErr == nil {
			catalogErr = writeJSON(filepath.Join(lease.scope, "catalog.json"), result)
		}
	}
	if err = lease.Close(); err != nil {
		return failed("credential_recovery_required")
	}
	if catalogErr != nil {
		return failed(fixedError(catalogErr))
	}
	if result.Status != "connected" {
		return failed("tool_sync_failed")
	}
	return result
}

func (m *Manager) acquireDriverTask(ctx context.Context, binding protocol.AgentAppTaskBinding, options TaskOptions) (*Lease, error) {
	lifetime := options.Lifetime
	if lifetime == nil {
		lifetime = ctx
	}
	lease, err := m.openDriverLease(ctx, lifetime, bindingCommand(binding), options.Executable, false, &binding.GrantID)
	if err != nil {
		return nil, err
	}
	catalog, err := lease.client.Catalog(ctx)
	if err != nil || catalog.Status != "connected" {
		_ = lease.Close()
		if err != nil {
			return nil, errors.New(fixedError(err))
		}
		return nil, errors.New("tool_sync_failed")
	}
	config, stop, err := serveNativeAccountTools(lifetime, binding.PluginID, catalog.Tools, binding.EnabledTools, lease.client)
	if err != nil {
		_ = lease.Close()
		return nil, err
	}
	lease.stopBroker = stop
	var bridge struct {
		Servers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(config, &bridge) != nil || bridge.Servers[binding.PluginID].URL == "" {
		stop()
		_ = lease.Close()
		return nil, errors.New("invalid_application_bridge")
	}
	return &Lease{MCPConfig: config, BridgeURL: bridge.Servers[binding.PluginID].URL, nativeClose: lease.Close}, nil
}
