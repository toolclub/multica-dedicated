package appsruntime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

type opencodeAccountDriver struct{}

type opencodeAccountClient struct {
	app                                    adapter
	dir, executable                        string
	ctx                                    context.Context
	cancel                                 context.CancelFunc
	mu                                     sync.Mutex
	command                                *exec.Cmd
	process                                *ownedNativeProcess
	cleanupFailed                          atomic.Bool
	done                                   chan struct{}
	base, password                         string
	authorizationURL, oauthState, redirect string
	connected                              bool
	initialized                            bool
	version                                string
	session                                string
	nextID                                 int
	closed                                 bool
	closeOnce                              sync.Once
}

func (opencodeAccountDriver) Open(ctx context.Context, executable, dir string, app adapter, credentials json.RawMessage) (nativeAccountClient, error) {
	if !filepath.IsAbs(executable) || !filepath.IsAbs(dir) {
		return nil, errors.New("executable_unavailable")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errors.New("native_home_unavailable")
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("native_home_unavailable")
	}
	for _, name := range []string{"home", "data", "config", "state", "cache", "work", "tmp"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, errors.New("native_home_unavailable")
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("native_home_unavailable")
		}
		if err = os.Chmod(path, 0o700); err != nil {
			return nil, errors.New("native_home_unavailable")
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "data", "opencode"), 0o700); err != nil {
		return nil, errors.New("native_home_unavailable")
	}
	if info, err := os.Lstat(filepath.Join(dir, "data", "opencode")); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("native_home_unavailable")
	}
	if len(credentials) > 0 {
		clean, _, err := opencodeCredentialData(credentials, app, true)
		if err != nil {
			return nil, err
		}
		if err = atomicWrite(filepath.Join(dir, "data", "opencode", "mcp-auth.json"), clean); err != nil {
			return nil, errors.New("native_home_unavailable")
		}
	} else if err := os.Remove(filepath.Join(dir, "data", "opencode", "mcp-auth.json")); err != nil && !os.IsNotExist(err) {
		return nil, errors.New("native_home_unavailable")
	}
	lifetime, cancel := context.WithCancel(ctx)
	return &opencodeAccountClient{app: app, dir: dir, executable: executable, ctx: lifetime, cancel: cancel}, nil
}

// Only the native OAuth sidecar gets its own XDG roots. Model tasks retain their
// original HOME/model configuration and receive a task-local filtered MCP proxy.
func opencodeControlEnvironment(dir, password string) []string {
	allowed := map[string]bool{"PATH": true, "SYSTEMROOT": true, "WINDIR": true, "PATHEXT": true, "SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true, "HTTPS_PROXY": true, "HTTP_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true}
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if allowed[strings.ToUpper(key)] {
			env = append(env, entry)
		}
	}
	return append(env,
		"HOME="+filepath.Join(dir, "home"), "USERPROFILE="+filepath.Join(dir, "home"),
		"APPDATA="+filepath.Join(dir, "config"), "LOCALAPPDATA="+filepath.Join(dir, "data"),
		"OPENCODE_TEST_HOME="+filepath.Join(dir, "home"),
		"XDG_DATA_HOME="+filepath.Join(dir, "data"),
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"),
		"XDG_CACHE_HOME="+filepath.Join(dir, "cache"),
		"XDG_STATE_HOME="+filepath.Join(dir, "state"),
		"TMPDIR="+filepath.Join(dir, "tmp"), "TMP="+filepath.Join(dir, "tmp"), "TEMP="+filepath.Join(dir, "tmp"),
		"OPENCODE_CONFIG="+filepath.Join(dir, "config", "opencode.json"),
		"OPENCODE_DISABLE_PROJECT_CONFIG=1", "OPENCODE_DISABLE_MODELS_FETCH=1",
		"OPENCODE_SERVER_USERNAME=opencode", "OPENCODE_SERVER_PASSWORD="+password)
}

func (c *opencodeAccountClient) start(ctx context.Context, redirect string) error {
	if c.closed {
		return errors.New("native_process_exited")
	}
	if c.command != nil {
		return nil
	}
	server := map[string]any{"type": "remote", "url": c.app.endpoint, "enabled": false}
	if redirect != "" {
		server["oauth"] = map[string]any{"redirectUri": redirect}
	}
	if err := writeJSON(filepath.Join(c.dir, "config", "opencode.json"), map[string]any{"mcp": map[string]any{c.app.server: server}}); err != nil {
		return errors.New("native_configuration_failed")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return errors.New("native_start_failed")
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	c.base = "http://127.0.0.1:" + strconv.Itoa(port)
	c.password = rand.Text()
	command := exec.CommandContext(c.ctx, c.executable, "--pure", "serve", "--hostname", "127.0.0.1", "--port", strconv.Itoa(port))
	command.Dir = filepath.Join(c.dir, "work")
	command.Env = opencodeControlEnvironment(c.dir, c.password)
	command.Stdin = nil
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	c.command = command
	c.process = startNativeProcess(c.ctx, command)
	c.done = c.process.done
	startup, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		attempt, stop := context.WithTimeout(startup, time.Second)
		var health struct {
			Healthy bool `json:"healthy"`
		}
		err = c.request(attempt, http.MethodGet, "/global/health", nil, &health)
		stop()
		if err == nil && health.Healthy {
			return nil
		}
		select {
		case <-startup.Done():
			return errors.New("native_start_failed")
		case <-c.done:
			return errors.New("native_process_exited")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (c *opencodeAccountClient) request(ctx context.Context, method, path string, payload, target any) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return errors.New("native_protocol_failed")
		}
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return errors.New("native_protocol_failed")
	}
	request.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("opencode:"+c.password)))
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("native_redirect_rejected") }}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("native_request_failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("native_request_failed")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8<<20+1))
	if err != nil || len(raw) > 8<<20 {
		return errors.New("native_protocol_failed")
	}
	if target != nil && json.Unmarshal(raw, target) != nil {
		return errors.New("native_protocol_failed")
	}
	return nil
}

func (c *opencodeAccountClient) path(suffix string) string {
	return "/mcp/" + url.PathEscape(c.app.server) + suffix + "?directory=" + url.QueryEscape(filepath.Join(c.dir, "work"))
}

func (c *opencodeAccountClient) Login(ctx context.Context, redirect string) (nativeLogin, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if redirect == "" {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nativeLogin{}, errors.New("native_callback_busy")
		}
		redirect = "http://" + listener.Addr().String() + "/callback"
		_ = listener.Close()
	}
	if err := validatePlatformRedirect(redirect); err != nil {
		return nativeLogin{}, errors.New("invalid_callback")
	}
	if err := c.start(ctx, redirect); err != nil {
		return nativeLogin{}, err
	}
	var result struct {
		URL   string `json:"authorizationUrl"`
		State string `json:"oauthState"`
	}
	if err := c.request(ctx, http.MethodPost, c.path("/auth"), nil, &result); err != nil {
		return nativeLogin{}, err
	}
	parsed, err := url.Parse(result.URL)
	if err != nil || parsed.Scheme != "https" || parsed.Host != c.app.authorizationHost || parsed.Path != c.app.authorizationPath || parsed.Query().Get("state") != result.State || len(result.State) < 16 || parsed.Query().Get("resource") != c.app.endpoint {
		return nativeLogin{}, errors.New("invalid_authorization_url")
	}
	c.authorizationURL = result.URL
	c.oauthState = result.State
	c.redirect = parsed.Query().Get("redirect_uri")
	return nativeLogin{AuthorizationURL: result.URL}, nil
}

func (c *opencodeAccountClient) CompleteLogin(ctx context.Context, callbackURL string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	parsed, err := url.Parse(callbackURL)
	expected, parseErr := url.Parse(c.redirect)
	if err != nil || parseErr != nil || expected.Host == "" || parsed.Scheme != expected.Scheme || parsed.Host != expected.Host || parsed.Path != expected.Path || parsed.User != nil || parsed.Fragment != "" || subtle.ConstantTimeCompare([]byte(parsed.Query().Get("state")), []byte(c.oauthState)) != 1 || parsed.Query().Get("code") == "" {
		return errors.New("invalid_callback")
	}
	if issuer := parsed.Query().Get("iss"); issuer != "" && issuer != c.app.issuer {
		return errors.New("invalid_callback")
	}
	var status struct {
		Status string `json:"status"`
	}
	if err = c.request(ctx, http.MethodPost, c.path("/auth/callback"), map[string]string{"code": parsed.Query().Get("code")}, &status); err != nil {
		return err
	}
	if status.Status != "connected" {
		return errors.New("authorization_rejected")
	}
	c.connected = true
	c.oauthState = ""
	c.authorizationURL = ""
	return nil
}

func (c *opencodeAccountClient) connect(ctx context.Context) error {
	if err := c.start(ctx, ""); err != nil {
		return err
	}
	if err := c.request(ctx, http.MethodPost, c.path("/connect"), nil, nil); err != nil {
		return err
	}
	var statuses map[string]struct {
		Status string `json:"status"`
	}
	if err := c.request(ctx, http.MethodGet, "/mcp?directory="+url.QueryEscape(filepath.Join(c.dir, "work")), nil, &statuses); err != nil {
		return err
	}
	if statuses[c.app.server].Status != "connected" {
		return errors.New("reauthorization_required")
	}
	c.connected = true
	c.session = ""
	c.initialized = false
	return nil
}

func (c *opencodeAccountClient) Credentials() (json.RawMessage, error) {
	if c.cleanupFailed.Load() {
		return nil, errors.New("credential_recovery_required")
	}
	raw, err := readPrivateFile(filepath.Join(c.dir, "data", "opencode", "mcp-auth.json"))
	if err != nil {
		return nil, errors.New("native_credentials_unavailable")
	}
	clean, _, err := opencodeCredentialData(raw, c.app, true)
	return clean, err
}

func opencodeCredentialData(raw json.RawMessage, app adapter, requireToken bool) (json.RawMessage, string, error) {
	var store map[string]json.RawMessage
	if len(raw) > 1<<20 || json.Unmarshal(raw, &store) != nil {
		return nil, "", errors.New("invalid_native_store")
	}
	var entry struct {
		ServerURL string `json:"serverUrl"`
		Tokens    struct {
			Access string `json:"accessToken"`
		} `json:"tokens"`
	}
	selected, ok := store[app.server]
	if !ok || json.Unmarshal(selected, &entry) != nil || entry.ServerURL != app.endpoint || (requireToken && entry.Tokens.Access == "") {
		return nil, "", errors.New("reauthorization_required")
	}
	var scoped map[string]json.RawMessage
	if json.Unmarshal(selected, &scoped) != nil {
		return nil, "", errors.New("invalid_native_store")
	}
	delete(scoped, "codeVerifier")
	delete(scoped, "oauthState")
	selected, err := json.Marshal(scoped)
	if err != nil {
		return nil, "", errors.New("invalid_native_store")
	}
	clean, err := json.Marshal(map[string]json.RawMessage{app.server: selected})
	if err != nil {
		return nil, "", errors.New("invalid_native_store")
	}
	return clean, entry.Tokens.Access, nil
}

var errOpencodeMCPUnauthorized = errors.New("opencode_mcp_unauthorized")

func (c *opencodeAccountClient) Catalog(ctx context.Context) (protocol.AgentAppResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.authorizationURL != "" {
		// The normal native connect path can start another OAuth flow and
		// replace the pending login's PKCE verifier. Polling must never call it.
		// A completed-but-timed-out native callback can still be recovered from
		// the token store, but only for this login's exact registered client.
		raw, err := c.Credentials()
		var store map[string]struct {
			Client struct {
				ID string `json:"clientId"`
			} `json:"clientInfo"`
		}
		authorization, parseErr := url.Parse(c.authorizationURL)
		if err != nil || parseErr != nil || json.Unmarshal(raw, &store) != nil || authorization.Query().Get("client_id") == "" || store[c.app.server].Client.ID != authorization.Query().Get("client_id") {
			return protocol.AgentAppResult{}, errors.New("reauthorization_required")
		}
		c.connected = true
		c.authorizationURL = ""
		c.oauthState = ""
	}
	if !c.connected {
		if err := c.connect(ctx); err != nil {
			return protocol.AgentAppResult{}, err
		}
	}
	var catalog struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Schema      json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
		Cursor string `json:"nextCursor"`
	}
	if err := c.mcpRequest(ctx, "tools/list", map[string]any{}, &catalog); err != nil {
		return protocol.AgentAppResult{}, err
	}
	if len(catalog.Tools) == 0 || len(catalog.Tools) > 512 || catalog.Cursor != "" {
		return protocol.AgentAppResult{}, errors.New("catalog_limit_exceeded")
	}
	result := protocol.AgentAppResult{Status: "connected", AccountName: "default", Tools: []protocol.AgentAppTool{}}
	seen := map[string]bool{}
	for _, tool := range catalog.Tools {
		if tool.Name == "" || seen[tool.Name] || len(tool.Name) > 128 || len(tool.Description) > 16<<10 || len(tool.Schema) > 256<<10 || !json.Valid(tool.Schema) {
			return protocol.AgentAppResult{}, errors.New("catalog_limit_exceeded")
		}
		seen[tool.Name] = true
		result.Tools = append(result.Tools, protocol.AgentAppTool{Name: tool.Name, Description: tool.Description, InputSchema: tool.Schema, Enabled: true})
	}
	sort.Slice(result.Tools, func(i, j int) bool { return result.Tools[i].Name < result.Tools[j].Name })
	var resources struct {
		Resources []json.RawMessage `json:"resources"`
	}
	if err := c.mcpRequest(ctx, "resources/list", map[string]any{}, &resources); err == nil {
		result.ResourceCount = len(resources.Resources)
	}
	return result, nil
}

func (c *opencodeAccountClient) CallTool(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		if err := c.connect(ctx); err != nil {
			return nil, err
		}
	}
	var result json.RawMessage
	err := c.mcpRequest(ctx, "tools/call", map[string]any{"name": name, "arguments": arguments}, &result)
	return result, err
}

func (c *opencodeAccountClient) mcpRequest(ctx context.Context, method string, params, target any) error {
	for attempt := 0; attempt < 2; attempt++ {
		raw, err := c.Credentials()
		if err != nil {
			return err
		}
		_, token, err := opencodeCredentialData(raw, c.app, true)
		if err != nil {
			return err
		}
		if !c.initialized {
			var initialized struct {
				Version string `json:"protocolVersion"`
			}
			err = c.officialRequest(ctx, token, "initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "OpenCode", "version": "native-account-bridge"}}, &initialized, false)
			if err == nil {
				if initialized.Version != "2025-03-26" && initialized.Version != "2024-11-05" {
					return errors.New("mcp_protocol_failed")
				}
				c.version = initialized.Version
				err = c.officialRequest(ctx, token, "notifications/initialized", map[string]any{}, nil, true)
			}
			if err != nil {
				if errors.Is(err, errOpencodeMCPUnauthorized) && attempt == 0 {
					if err = c.connect(ctx); err != nil {
						return err
					}
					continue
				}
				return errors.New("mcp_connection_failed")
			}
			c.initialized = true
		}
		err = c.officialRequest(ctx, token, method, params, target, false)
		if errors.Is(err, errOpencodeMCPUnauthorized) && attempt == 0 {
			if err = c.connect(ctx); err != nil {
				return err
			}
			continue
		}
		if errors.Is(err, errOpencodeMCPUnauthorized) {
			return errors.New("reauthorization_required")
		}
		return err
	}
	return errors.New("reauthorization_required")
}

func (c *opencodeAccountClient) officialRequest(ctx context.Context, token, method string, params, target any, notification bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	expected, parseErr := url.Parse(c.app.endpoint)
	if parseErr != nil || expected.Hostname() == "" {
		return errors.New("invalid_application_endpoint")
	}
	endpoint, err := remotemcp.ValidatePublicHTTPSEndpoint(ctx, c.app.endpoint, []string{expected.Hostname()}, nil)
	if err != nil {
		return errors.New("invalid_application_endpoint")
	}
	c.nextID++
	id := c.nextID
	payload := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if !notification {
		payload["id"] = id
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return errors.New("mcp_protocol_failed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(raw))
	if err != nil {
		return errors.New("mcp_protocol_failed")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if c.version != "" {
		request.Header.Set("MCP-Protocol-Version", c.version)
	}
	if c.session != "" {
		request.Header.Set("Mcp-Session-Id", c.session)
	}
	response, err := remotemcp.NewSecureHTTPClient(endpoint).Do(request)
	if err != nil {
		return errors.New("mcp_request_failed")
	}
	defer response.Body.Close()
	if response.StatusCode == 401 {
		return errOpencodeMCPUnauthorized
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("mcp_request_failed")
	}
	if session := response.Header.Get("Mcp-Session-Id"); session != "" {
		if len(session) > 4096 {
			return errors.New("mcp_protocol_failed")
		}
		c.session = session
	}
	if notification {
		return nil
	}
	type replyType struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	var reply replyType
	if strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		scanner := bufio.NewScanner(io.LimitReader(response.Body, remotemcp.MaxResponseBytes+1))
		scanner.Buffer(make([]byte, 4096), remotemcp.MaxResponseBytes+1)
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var candidate replyType
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &candidate) == nil && candidate.ID == id {
				reply = candidate
				break
			}
		}
		if scanner.Err() != nil {
			return errors.New("mcp_protocol_failed")
		}
	} else {
		raw, err = io.ReadAll(io.LimitReader(response.Body, remotemcp.MaxResponseBytes+1))
		if err != nil || len(raw) > remotemcp.MaxResponseBytes || json.Unmarshal(raw, &reply) != nil {
			return errors.New("mcp_protocol_failed")
		}
	}
	if reply.ID != id || len(reply.Error) > 0 {
		return errors.New("mcp_tool_failed")
	}
	if target != nil && json.Unmarshal(reply.Result, target) != nil {
		return errors.New("mcp_protocol_failed")
	}
	return nil
}

func (c *opencodeAccountClient) Close() {
	c.closeOnce.Do(func() {
		c.cancel()
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.process != nil {
			if err := c.process.Stop(); err != nil {
				c.cleanupFailed.Store(true)
			}
		}
		c.closed = true
	})
}
