package appsruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

type claudeAccountDriver struct{}

type claudeAccountClient struct {
	mu              sync.Mutex
	app             adapter
	dir             string
	rpc             *claudeControl
	closeOnce       sync.Once
	credentialError error
	credentialMu    sync.Mutex
}

func (claudeAccountDriver) Open(ctx context.Context, executable, dir string, app adapter, credentials json.RawMessage) (nativeAccountClient, error) {
	if executable == "" || !filepath.IsAbs(executable) || !filepath.IsAbs(dir) {
		return nil, errors.New("executable_unavailable")
	}
	for _, sub := range []string{"home", "config", "work", "tmp"} {
		path := filepath.Join(dir, sub)
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, errors.New("native_home_unavailable")
		}
		if info, err := os.Lstat(path); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("native_home_unavailable")
		}
		if err := os.Chmod(path, 0o700); err != nil {
			return nil, errors.New("native_home_unavailable")
		}
	}
	if len(credentials) != 0 {
		clean, _, err := claudeCredentialData(credentials, app, true)
		if err != nil {
			return nil, err
		}
		if err := atomicWrite(filepath.Join(dir, "config", ".credentials.json"), clean); err != nil {
			return nil, errors.New("native_home_unavailable")
		}
	} else if err := os.Remove(filepath.Join(dir, "config", ".credentials.json")); err != nil && !os.IsNotExist(err) {
		return nil, errors.New("native_home_unavailable")
	}
	mcp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{app.server: map[string]any{"type": "http", "url": app.endpoint}}})
	mcpPath := filepath.Join(dir, "mcp.json")
	if err := atomicWrite(mcpPath, mcp); err != nil {
		return nil, errors.New("native_configuration_failed")
	}
	command := exec.CommandContext(ctx, executable, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--no-session-persistence", "--setting-sources", "user", "--strict-mcp-config", "--mcp-config", mcpPath)
	command.Dir = filepath.Join(dir, "work")
	command.Env = claudeControlEnvironment(dir)
	command.Stderr = io.Discard
	rpc, err := startClaudeControl(ctx, command)
	if err != nil {
		return nil, err
	}
	initializeCtx, cancelInitialize := context.WithTimeout(ctx, 20*time.Second)
	defer cancelInitialize()
	if err = rpc.request(initializeCtx, map[string]any{"subtype": "initialize"}, nil); err != nil {
		rpc.Close()
		return nil, err
	}
	return &claudeAccountClient{app: app, dir: dir, rpc: rpc}, nil
}

// The control process never receives a user/model credential. It only handles
// MCP control requests; no user message is sent to start a model turn.
func claudeControlEnvironment(dir string) []string {
	allowed := map[string]bool{"PATH": true, "SYSTEMROOT": true, "WINDIR": true, "PATHEXT": true, "CLAUDE_CODE_GIT_BASH_PATH": true, "SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true, "HTTPS_PROXY": true, "HTTP_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true, "https_proxy": true, "http_proxy": true, "all_proxy": true, "no_proxy": true}
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if allowed[strings.ToUpper(key)] {
			env = append(env, entry)
		}
	}
	env = append(env, claudePlatformEnvironment()...)
	return append(env, "HOME="+claudeNativeHome(dir), "USERPROFILE="+filepath.Join(dir, "home"), "APPDATA="+filepath.Join(dir, "config"), "LOCALAPPDATA="+filepath.Join(dir, "config"), "CLAUDE_CONFIG_DIR="+filepath.Join(dir, "config"), "CLAUDE_SECURESTORAGE_CONFIG_DIR="+filepath.Join(dir, "config"), "XDG_CONFIG_HOME="+filepath.Join(dir, "config"), "TMPDIR="+filepath.Join(dir, "tmp"), "TMP="+filepath.Join(dir, "tmp"), "TEMP="+filepath.Join(dir, "tmp"), "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "ANTHROPIC_API_KEY=multica-native-control-no-model")
}

func (c *claudeAccountClient) Login(ctx context.Context, redirect string) (nativeLogin, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	request := map[string]any{"subtype": "mcp_authenticate", "serverName": c.app.server}
	if redirect != "" {
		request["redirectUri"] = redirect
	}
	var response struct {
		URL string `json:"authUrl"`
	}
	if err := c.rpc.request(ctx, request, &response); err != nil {
		return nativeLogin{}, err
	}
	if response.URL == "" {
		return nativeLogin{}, errors.New("native_oauth_unsupported")
	}
	return nativeLogin{AuthorizationURL: response.URL}, nil
}

func (c *claudeAccountClient) CompleteLogin(ctx context.Context, callbackURL string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rpc.request(ctx, map[string]any{"subtype": "mcp_oauth_callback_url", "serverName": c.app.server, "callbackUrl": callbackURL}, nil)
}

func (c *claudeAccountClient) Catalog(ctx context.Context) (protocol.AgentAppResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// During sign-in the native callback owns the pending OAuth flow. Do not
	// reconnect its transport until that flow has actually persisted a token.
	if _, err := c.Credentials(); err != nil {
		return protocol.AgentAppResult{}, err
	}
	// Native reconnect owns token refresh. The direct metadata request below
	// uses only the newly persisted access token; it never implements refresh.
	if err := c.rpc.request(ctx, map[string]any{"subtype": "mcp_reconnect", "serverName": c.app.server}, nil); err != nil {
		return protocol.AgentAppResult{}, err
	}
	for {
		var response struct {
			Servers []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"mcpServers"`
		}
		if err := c.rpc.request(ctx, map[string]any{"subtype": "mcp_status"}, &response); err != nil {
			return protocol.AgentAppResult{}, err
		}
		for _, server := range response.Servers {
			if server.Name != c.app.server {
				continue
			}
			switch server.Status {
			case "connected":
				raw, err := c.Credentials()
				if err != nil {
					return protocol.AgentAppResult{}, err
				}
				_, token, err := claudeCredentialData(raw, c.app, true)
				if err != nil {
					return protocol.AgentAppResult{}, err
				}
				return claudeSchemaCatalog(ctx, c.app.endpoint, token)
			case "needs-auth", "needs_auth":
				return protocol.AgentAppResult{}, errors.New("reauthorization_required")
			case "failed":
				return protocol.AgentAppResult{}, errors.New("tool_sync_failed")
			}
		}
		select {
		case <-ctx.Done():
			return protocol.AgentAppResult{}, errors.New("tool_sync_failed")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (c *claudeAccountClient) CallTool(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if name == "" || len(name) > 128 || !json.Valid(args) {
		return nil, errors.New("invalid_tool_call")
	}
	var result map[string]json.RawMessage
	if err := c.rpc.request(ctx, map[string]any{"subtype": "mcp_call", "tool": "mcp__" + c.app.server + "__" + name, "arguments": args}, &result); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("native_protocol_failed")
	}
	// Claude can flatten text results from an upstream MCP server.
	// Preserve structured output, error flags and any existing content blocks.
	if content := result["content"]; len(content) > 0 && content[0] == '"' {
		var value string
		if err := json.Unmarshal(content, &value); err != nil {
			return nil, errors.New("native_protocol_failed")
		}
		result["content"], _ = json.Marshal([]map[string]string{{"type": "text", "text": value}})
	}
	return json.Marshal(result)
}

func (c *claudeAccountClient) Credentials() (json.RawMessage, error) {
	c.credentialMu.Lock()
	defer c.credentialMu.Unlock()
	if c.credentialError != nil {
		return nil, c.credentialError
	}
	if c.rpc != nil && c.rpc.cleanupError() != nil {
		return nil, errors.New("credential_recovery_required")
	}
	raw, err := readClaudeCredentialStore(c.dir)
	if err != nil {
		return nil, errors.New("reauthorization_required")
	}
	clean, _, err := claudeCredentialData(raw, c.app, true)
	return clean, err
}

func (c *claudeAccountClient) Close() {
	c.closeOnce.Do(func() {
		c.credentialMu.Lock()
		defer c.credentialMu.Unlock()
		if err := c.rpc.Close(); err != nil {
			c.credentialError = errors.New("credential_recovery_required")
			return
		}
		raw, err := readClaudeCredentialStore(c.dir)
		if os.IsNotExist(err) {
			return
		}
		if err == nil {
			raw, _, err = claudeCredentialData(raw, c.app, false)
		}
		if err == nil {
			err = atomicWrite(filepath.Join(c.dir, "config", ".credentials.json"), raw)
		}
		if err == nil {
			err = removeClaudeCredentialStore(c.dir)
		}
		if err != nil {
			c.credentialError = errors.New("credential_recovery_required")
		}
	})
}

// Keep native OAuth discovery/client metadata intact while excluding every
// unrelated OAuth scope and all Claude model/account credentials.
func claudeCredentialData(raw json.RawMessage, app adapter, requireToken bool) (json.RawMessage, string, error) {
	var store struct {
		OAuth map[string]json.RawMessage `json:"mcpOAuth"`
	}
	if len(raw) > 2<<20 || json.Unmarshal(raw, &store) != nil || len(store.OAuth) != 1 {
		return nil, "", errors.New("invalid_native_credentials")
	}
	for key, value := range store.OAuth {
		var entry struct {
			Name  string `json:"serverName"`
			URL   string `json:"serverUrl"`
			Token string `json:"accessToken"`
		}
		if json.Unmarshal(value, &entry) != nil || entry.Name != app.server || entry.URL != app.endpoint || !strings.HasPrefix(key, app.server+"|") || requireToken && entry.Token == "" {
			return nil, "", errors.New("reauthorization_required")
		}
		out, _ := json.Marshal(map[string]any{"mcpOAuth": map[string]json.RawMessage{key: value}})
		return out, entry.Token, nil
	}
	return nil, "", errors.New("reauthorization_required")
}

type claudeControl struct {
	process   *ownedNativeProcess
	in        io.WriteCloser
	out       io.ReadCloser
	mu        sync.Mutex
	pending   map[string]chan rpcReply
	next      uint64
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func startClaudeControl(ctx context.Context, cmd *exec.Cmd) (*claudeControl, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, errors.New("native_start_failed")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, errors.New("native_start_failed")
	}
	r := &claudeControl{process: startNativeProcess(ctx, cmd), in: in, out: out, pending: map[string]chan rpcReply{}, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 64<<10), 16<<20)
		for scanner.Scan() {
			var message struct {
				Type      string `json:"type"`
				RequestID string `json:"request_id"`
				Response  struct {
					Subtype string          `json:"subtype"`
					ID      string          `json:"request_id"`
					Result  json.RawMessage `json:"response"`
					Error   string          `json:"error"`
				} `json:"response"`
			}
			if json.Unmarshal(scanner.Bytes(), &message) != nil {
				continue
			}
			if message.Type == "control_request" {
				_ = r.send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": message.RequestID, "error": "Interactive requests are unavailable in application authorization"}})
				continue
			}
			if message.Type != "control_response" {
				continue
			}
			r.mu.Lock()
			ch := r.pending[message.Response.ID]
			delete(r.pending, message.Response.ID)
			r.mu.Unlock()
			if ch != nil {
				ch <- rpcReply{result: message.Response.Result, failed: message.Response.Subtype != "success", code: "native_request_failed"}
			}
		}
		if scanner.Err() != nil {
			if err := r.process.Stop(); err != nil {
				r.mu.Lock()
				r.closeErr = err
				r.mu.Unlock()
			}
		}
		<-r.process.done
	}()
	return r, nil
}

func (r *claudeControl) send(value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return errors.New("native_protocol_failed")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err = r.in.Write(append(raw, '\n')); err != nil {
		return errors.New("native_protocol_failed")
	}
	return nil
}

func (r *claudeControl) request(ctx context.Context, request any, target any) error {
	r.mu.Lock()
	r.next++
	id := strconv.FormatUint(r.next, 10)
	ch := make(chan rpcReply, 1)
	r.pending[id] = ch
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.pending, id); r.mu.Unlock() }()
	if err := r.send(map[string]any{"type": "control_request", "request_id": id, "request": request}); err != nil {
		return err
	}
	select {
	case reply := <-ch:
		if reply.failed {
			return errors.New(reply.code)
		}
		if target != nil && json.Unmarshal(reply.result, target) != nil {
			return errors.New("native_protocol_failed")
		}
		return nil
	case <-ctx.Done():
		return errors.New("native_request_expired")
	case <-r.done:
		return errors.New("native_process_exited")
	case <-r.process.done:
		return errors.New("native_process_exited")
	}
}

func (r *claudeControl) cleanupError() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeErr
}

func (r *claudeControl) Close() error {
	r.closeOnce.Do(func() {
		_ = r.in.Close()
		if err := r.process.Stop(); err != nil {
			r.mu.Lock()
			r.closeErr = err
			r.mu.Unlock()
		}
		_ = r.out.Close()
	})
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		r.mu.Lock()
		r.closeErr = errors.New("native_process_cleanup_failed")
		r.mu.Unlock()
	}
	return r.cleanupError()
}

// Claude's status API omits input schemas. Read the standard MCP metadata with
// the native-refreshed token only inside this private account driver.
func claudeSchemaCatalog(ctx context.Context, rawEndpoint, token string) (protocol.AgentAppResult, error) {
	endpoint, err := remotemcp.ValidatePublicHTTPSEndpoint(ctx, rawEndpoint, nil, nil)
	if err != nil {
		return protocol.AgentAppResult{}, errors.New("tool_sync_failed")
	}
	client := remotemcp.NewSecureHTTPClient(endpoint)
	defer client.CloseIdleConnections()
	session, version := "", "2025-03-26"
	var initialized struct {
		Version string `json:"protocolVersion"`
	}
	if err = claudeMetadataRequest(ctx, client, endpoint, token, &session, version, 1, "initialize", map[string]any{"protocolVersion": version, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "multica-agent-apps", "version": "1"}}, &initialized); err != nil {
		return protocol.AgentAppResult{}, err
	}
	switch initialized.Version {
	case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
		version = initialized.Version
	default:
		return protocol.AgentAppResult{}, errors.New("tool_sync_failed")
	}
	if err = claudeMetadataRequest(ctx, client, endpoint, token, &session, version, 0, "notifications/initialized", map[string]any{}, nil); err != nil {
		return protocol.AgentAppResult{}, err
	}
	result := protocol.AgentAppResult{Status: "connected", AccountName: "default", Tools: []protocol.AgentAppTool{}}
	cursor := ""
	seenCursor, seenTools := map[string]bool{}, map[string]bool{}
	for page := 0; page < 32; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var response struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Schema      json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
			Next string `json:"nextCursor"`
		}
		if err = claudeMetadataRequest(ctx, client, endpoint, token, &session, version, page+2, "tools/list", params, &response); err != nil {
			return protocol.AgentAppResult{}, err
		}
		for _, tool := range response.Tools {
			if tool.Name == "" || len(tool.Name) > 128 || seenTools[tool.Name] || len(tool.Description) > 16<<10 || len(tool.Schema) > 256<<10 || !json.Valid(tool.Schema) || len(result.Tools) >= 512 {
				return protocol.AgentAppResult{}, errors.New("invalid_tool_catalog")
			}
			var schema map[string]any
			if json.Unmarshal(tool.Schema, &schema) != nil || schema == nil {
				return protocol.AgentAppResult{}, errors.New("invalid_tool_catalog")
			}
			seenTools[tool.Name] = true
			result.Tools = append(result.Tools, protocol.AgentAppTool{Name: tool.Name, Description: tool.Description, InputSchema: tool.Schema, Enabled: true})
		}
		if response.Next == "" {
			sort.Slice(result.Tools, func(i, j int) bool { return result.Tools[i].Name < result.Tools[j].Name })
			return result, nil
		}
		if seenCursor[response.Next] || len(response.Next) > 4096 {
			return protocol.AgentAppResult{}, errors.New("invalid_tool_catalog")
		}
		seenCursor[response.Next] = true
		cursor = response.Next
	}
	return protocol.AgentAppResult{}, errors.New("catalog_limit_exceeded")
}

func claudeMetadataRequest(ctx context.Context, client *http.Client, endpoint *url.URL, token string, session *string, version string, id int, method string, params any, target any) error {
	message := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if id != 0 {
		message["id"] = id
	}
	raw, _ := json.Marshal(message)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(raw))
	if err != nil {
		return errors.New("tool_sync_failed")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("MCP-Protocol-Version", version)
	if *session != "" {
		request.Header.Set("Mcp-Session-Id", *session)
	}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("tool_sync_failed")
	}
	defer response.Body.Close()
	if response.StatusCode == 401 || response.StatusCode == 403 {
		return errors.New("reauthorization_required")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("tool_sync_failed")
	}
	if value := response.Header.Get("Mcp-Session-Id"); value != "" {
		if len(value) > 4096 {
			return errors.New("tool_sync_failed")
		}
		*session = value
	}
	if id == 0 {
		return nil
	}
	var payload []byte
	limited := io.LimitReader(response.Body, (4<<20)+1)
	if strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream") {
		scanner := bufio.NewScanner(limited)
		scanner.Buffer(make([]byte, 4096), 4<<20)
		var data []byte
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if len(data) != 0 {
					var m struct {
						ID int `json:"id"`
					}
					if json.Unmarshal(data, &m) == nil && m.ID == id {
						payload = data
						break
					}
					data = nil
				}
				continue
			}
			if strings.HasPrefix(line, "data:") {
				if len(data) > 0 {
					data = append(data, '\n')
				}
				data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:"))...)
			}
		}
		if len(payload) == 0 {
			return errors.New("tool_sync_failed")
		}
	} else {
		payload, err = io.ReadAll(limited)
		if err != nil || len(payload) > 4<<20 {
			return errors.New("tool_sync_failed")
		}
	}
	var reply struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(payload, &reply) != nil || reply.ID != id || len(reply.Error) > 0 || len(reply.Result) == 0 {
		return errors.New("tool_sync_failed")
	}
	if target != nil && json.Unmarshal(reply.Result, target) != nil {
		return errors.New("tool_sync_failed")
	}
	return nil
}
