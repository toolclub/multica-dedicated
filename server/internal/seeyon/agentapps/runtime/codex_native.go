package appsruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Codex uses its app-server callback in Manager.runConnect. It only uses
// this driver for an already authorized account.
type codexAccountDriver struct{}

func (codexAccountDriver) Open(ctx context.Context, executable, dir string, app adapter, credentials json.RawMessage) (nativeAccountClient, error) {
	if !validCredentialDocument(credentials) {
		return nil, errors.New("reauthorization_required")
	}
	if _, err := prepareNativeHome(dir, app, ""); err != nil {
		return nil, err
	}
	if err := atomicWrite(filepath.Join(dir, ".credentials.json"), credentials); err != nil {
		return nil, err
	}
	rpc, err := startIsolatedCodex(ctx, executable, dir)
	if err != nil {
		return nil, err
	}
	return &codexAccountClient{app: app, dir: dir, rpc: rpc}, nil
}

type codexAccountClient struct {
	app      adapter
	dir      string
	rpc      *nativeRPC
	mu       sync.Mutex
	threadID string
	closeErr error
}

func (c *codexAccountClient) Login(context.Context, string) (nativeLogin, error) {
	return nativeLogin{}, errors.New("unsupported_action")
}

func (c *codexAccountClient) CompleteLogin(context.Context, string) error {
	return errors.New("unsupported_action")
}

func (c *codexAccountClient) Catalog(ctx context.Context) (protocol.AgentAppResult, error) {
	return readCatalog(ctx, c.rpc, c.app)
}

func (c *codexAccountClient) toolThread(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.threadID == "" {
		var response struct {
			Thread struct{ ID string }
		}
		// App-server requires a thread for direct MCP calls. No model turn
		// is started and the tool-only thread has no persistent history.
		if err := c.rpc.request(ctx, "thread/start", map[string]any{"cwd": c.dir, "ephemeral": true, "approvalPolicy": "never"}, &response); err != nil {
			return "", err
		}
		if response.Thread.ID == "" {
			return "", errors.New("native_protocol_failed")
		}
		c.threadID = response.Thread.ID
	}
	return c.threadID, nil
}

func (c *codexAccountClient) CallTool(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
	thread, err := c.toolThread(ctx)
	if err != nil {
		return nil, err
	}
	var result json.RawMessage
	err = c.rpc.request(ctx, "mcpServer/tool/call", map[string]any{
		"threadId": thread, "server": c.app.server, "tool": name, "arguments": arguments,
	}, &result)
	return result, err
}

func (c *codexAccountClient) Close() { c.closeErr = c.rpc.Close() }

func (c *codexAccountClient) Credentials() (json.RawMessage, error) {
	if c.closeErr != nil {
		return nil, errors.New("credential_recovery_required")
	}
	entries, err := readCredentialEntries(filepath.Join(c.dir, ".credentials.json"), c.app)
	if err != nil {
		return nil, err
	}
	return json.Marshal(entries)
}

func startIsolatedCodex(ctx context.Context, executable, dir string) (*nativeRPC, error) {
	if !filepath.IsAbs(executable) || !filepath.IsAbs(dir) {
		return nil, errors.New("executable_unavailable")
	}
	command := exec.CommandContext(ctx, executable, "app-server")
	command.Dir = dir
	command.Env = []string{"CODEX_HOME=" + dir, "HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "USERPROFILE=" + dir, "APPDATA=" + dir, "LOCALAPPDATA=" + dir, "TMP=" + dir, "TEMP=" + dir, "TMPDIR=" + dir}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "PATH", "SYSTEMROOT", "WINDIR", "PATHEXT", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS", "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY":
			command.Env = append(command.Env, entry)
		}
	}
	return startNativeRPC(ctx, command)
}
