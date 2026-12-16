package appsruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/pelletier/go-toml/v2"
)

type scopeLock struct{ file *os.File }

func (lock *scopeLock) Close() { unlock(lock.file); _ = lock.file.Close() }

func acquireScopeLock(ctx context.Context, scope string, wait bool) (*scopeLock, error) {
	if err := os.MkdirAll(scope, 0o700); err != nil {
		return nil, errors.New("native_home_unavailable")
	}
	file, err := os.OpenFile(filepath.Join(scope, "account.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, errors.New("native_home_unavailable")
	}
	for {
		if err = tryLock(file); err == nil {
			return &scopeLock{file: file}, nil
		}
		if !wait {
			_ = file.Close()
			return nil, ErrAccountBusy
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, ErrAccountBusy
		case <-time.After(100 * time.Millisecond):
		}
	}
}

type activeTask struct {
	Home string `json:"home"`
}

// Lease serializes native OAuth store use for a specific account. Codex updates
// its store using atomic replacement, so symlinking just the file is insufficient.
// Copy-in/write-back happens under an OS lock. An unfinished journal blocks
// reuse after a crash because lock release does not prove an orphaned CLI has
// exited. Callers acquire multiple plugin leases in a stable plugin/account
// order to avoid lock inversion.
type Lease struct {
	BridgeURL       string
	MCPConfig       json.RawMessage
	scope, taskHome string
	adapter         adapter
	lock            *scopeLock
	once            sync.Once
	closeError      error
	nativeClose     func() error
}

type TaskOptions struct {
	Home       string
	Executable string
	Lifetime   context.Context
}

func (m *Manager) AcquireTask(ctx context.Context, binding protocol.AgentAppTaskBinding, options TaskOptions) (result *Lease, resultErr error) {
	if bindingAuthorizationProvider(binding) != "codex" {
		return m.acquireDriverTask(ctx, binding, options)
	}
	taskCodexHome := options.Home
	if binding.Provider != "codex" {
		return nil, errors.New("unsupported_authorization_provider")
	}
	command := bindingCommand(binding)
	scope, err := m.scope(command)
	if err != nil {
		return nil, errors.New("invalid_scope")
	}
	if !filepath.IsAbs(taskCodexHome) {
		return nil, errors.New("invalid_task_home")
	}
	taskCodexHome = filepath.Clean(taskCodexHome)
	if relative, err := filepath.Rel(m.root, taskCodexHome); err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return nil, errors.New("invalid_task_home")
	}
	info, err := os.Lstat(taskCodexHome)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("invalid_task_home")
	}
	lock, err := acquireScopeLock(ctx, scope, false)
	if err != nil {
		return nil, err
	}
	handedOff := false
	materialized := false
	var original map[string]json.RawMessage
	defer func() {
		if !handedOff {
			if materialized {
				var cleanupErr error
				if len(original) == 0 {
					cleanupErr = os.Remove(filepath.Join(taskCodexHome, ".credentials.json"))
				} else {
					cleanupErr = writeJSON(filepath.Join(taskCodexHome, ".credentials.json"), original)
				}
				if cleanupErr != nil && !os.IsNotExist(cleanupErr) {
					resultErr = ErrCredentialCleanup
				}
			}
			lock.Close()
		}
	}()
	a := adapters[binding.PluginID]
	if err = rejectUnfinishedTask(scope); err != nil {
		return nil, err
	}
	grantID, err := readGrantID(scope)
	if err != nil {
		return nil, err
	}
	if grantID != binding.GrantID {
		return nil, errors.New("grant_changed")
	}
	var catalog protocol.AgentAppResult
	if err = readPrivateJSON(filepath.Join(scope, "catalog.json"), &catalog); err != nil {
		return nil, errors.New("reauthorization_required")
	}
	available := make(map[string]bool, len(catalog.Tools))
	for _, tool := range catalog.Tools {
		available[tool.Name] = true
	}
	seen := map[string]bool{}
	for _, tool := range binding.EnabledTools {
		if !available[tool] || seen[tool] {
			err = errors.New("tool_selection_changed")
			return nil, err
		}
		seen[tool] = true
	}
	credentials, err := readCredentialEntries(filepath.Join(scope, "home", ".credentials.json"), a)
	if err != nil {
		return nil, errors.New("reauthorization_required")
	}
	target := filepath.Join(taskCodexHome, ".credentials.json")
	merged := map[string]json.RawMessage{}
	if _, statErr := os.Lstat(target); statErr == nil {
		if err = readPrivateJSON(target, &merged); err != nil {
			return nil, errors.New("invalid_task_credentials")
		}
	} else if !os.IsNotExist(statErr) {
		err = errors.New("invalid_task_credentials")
		return nil, err
	}
	original = make(map[string]json.RawMessage, len(merged))
	for key, value := range merged {
		original[key] = value
	}
	for key, value := range credentials {
		if _, exists := merged[key]; exists {
			err = errors.New("duplicate_task_credentials")
			return nil, err
		}
		merged[key] = value
	}
	configPath := filepath.Join(taskCodexHome, "config.toml")
	config := map[string]any{}
	configRaw, readErr := readPrivateFile(configPath)
	if readErr == nil {
		if err = toml.Unmarshal(configRaw, &config); err != nil {
			return nil, errors.New("invalid_task_config")
		}
	} else if !os.IsNotExist(readErr) {
		err = errors.New("invalid_task_config")
		return nil, err
	}
	config["mcp_oauth_credentials_store"] = "file"
	configRaw, err = toml.Marshal(config)
	if err != nil {
		return nil, errors.New("invalid_task_config")
	}
	if err = atomicWrite(configPath, configRaw); err != nil {
		return nil, errors.New("task_config_unavailable")
	}
	if err = writeJSON(target, merged); err != nil {
		return nil, errors.New("task_credentials_unavailable")
	}
	materialized = true
	if err = writeJSON(filepath.Join(scope, "active-task.json"), activeTask{Home: taskCodexHome}); err != nil {
		return nil, errors.New("task_journal_unavailable")
	}
	enabled := append([]string{}, binding.EnabledTools...)
	mcp, err := json.Marshal(map[string]any{"mcpServers": map[string]any{a.server: map[string]any{"type": "http", "url": a.endpoint, "enabled_tools": enabled}}})
	if err != nil {
		return nil, errors.New("invalid_task_config")
	}
	handedOff = true
	return &Lease{MCPConfig: mcp, scope: scope, taskHome: taskCodexHome, adapter: a, lock: lock}, nil
}

func (l *Lease) Close() error {
	l.once.Do(func() {
		if l.nativeClose != nil {
			l.closeError = l.nativeClose()
			return
		}
		defer l.lock.Close()
		credentials, err := readCredentialEntries(filepath.Join(l.taskHome, ".credentials.json"), l.adapter)
		if err != nil {
			l.closeError = errors.New("credential_writeback_required")
			return
		}
		if err = writeJSON(filepath.Join(l.scope, "home", ".credentials.json"), credentials); err != nil {
			l.closeError = errors.New("credential_writeback_required")
			return
		}
		// Task workspaces are persistent across turns; remove the finished
		// account's materialized secret while preserving other plugin stores.
		all := map[string]json.RawMessage{}
		if err = readPrivateJSON(filepath.Join(l.taskHome, ".credentials.json"), &all); err != nil {
			l.closeError = errors.New("task_credentials_cleanup_failed")
			return
		}
		for key := range credentials {
			delete(all, key)
		}
		if len(all) == 0 {
			err = os.Remove(filepath.Join(l.taskHome, ".credentials.json"))
		} else {
			err = writeJSON(filepath.Join(l.taskHome, ".credentials.json"), all)
		}
		if err != nil && !os.IsNotExist(err) {
			l.closeError = errors.New("task_credentials_cleanup_failed")
			return
		}
		// Clear the journal only after both persistence and scrubbing succeeded.
		// Any failure must make the next catalog/task report recovery required.
		if err = os.Remove(filepath.Join(l.scope, "active-task.json")); err != nil && !os.IsNotExist(err) {
			l.closeError = errors.New("credential_writeback_required")
		}
	})
	return l.closeError
}

func rejectUnfinishedTask(scope string) error {
	for _, name := range []string{"active-task.json", "grant-commit.json"} {
		if _, err := os.Lstat(filepath.Join(scope, name)); !os.IsNotExist(err) {
			return errors.New("credential_recovery_required")
		}
	}
	return nil
}

func readPrivateFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("invalid_private_file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 1<<20+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, errors.New("invalid_private_file")
	}
	return raw, nil
}

func readPrivateJSON(path string, target any) error {
	raw, err := readPrivateFile(path)
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, target) != nil {
		return errors.New("invalid_private_file")
	}
	return nil
}

func readCredentialEntries(path string, a adapter) (map[string]json.RawMessage, error) {
	var all map[string]json.RawMessage
	if err := readPrivateJSON(path, &all); err != nil {
		return nil, err
	}
	if len(all) > 32 {
		return nil, errors.New("invalid_native_store")
	}
	selected := map[string]json.RawMessage{}
	for key, value := range all {
		var entry struct {
			Server string `json:"server_name"`
			URL    string `json:"server_url"`
		}
		if json.Unmarshal(value, &entry) != nil {
			return nil, errors.New("invalid_native_store")
		}
		if entry.Server == a.server && entry.URL == a.endpoint {
			selected[key] = value
		}
	}
	if len(selected) == 0 {
		return nil, errors.New("reauthorization_required")
	}
	return selected, nil
}
