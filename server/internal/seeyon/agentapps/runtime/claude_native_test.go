package appsruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func TestClaudeCredentialDataRetainsOnlyScopedOAuth(t *testing.T) {
	app := adapters["figma"]
	raw := json.RawMessage(`{"claudeAiOauth":{"accessToken":"unrelated-model-secret"},"mcpOAuth":{"figma|synthetic":{"serverName":"figma","serverUrl":"https://mcp.figma.com/mcp","accessToken":"synthetic-access","refreshToken":"synthetic-refresh","clientId":"synthetic-client","discoveryState":{"version":1}}}}`)
	clean, token, err := claudeCredentialData(raw, app, true)
	if err != nil || token != "synthetic-access" || strings.Contains(string(clean), "unrelated-model-secret") || !strings.Contains(string(clean), "discoveryState") || !strings.Contains(string(clean), "synthetic-refresh") {
		t.Fatalf("scoped credential export failed: %v", err)
	}
	for name, bad := range map[string]string{
		"other server":    strings.Replace(string(raw), `"serverName":"figma"`, `"serverName":"other"`, 1),
		"other endpoint":  strings.Replace(string(raw), "https://mcp.figma.com/mcp", "https://example.invalid/mcp", 1),
		"missing grant":   strings.Replace(string(raw), `"accessToken":"synthetic-access"`, `"accessToken":""`, 1),
		"malformed":       `{"mcpOAuth":null}`,
		"multiple scopes": `{"mcpOAuth":{"figma|a":{},"figma|b":{}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := claudeCredentialData(json.RawMessage(bad), app, true); err == nil {
				t.Fatal("accepted invalid credential scope")
			}
		})
	}
}

func TestClaudeControlEnvironmentExcludesModelIdentity(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "synthetic-global-model")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "synthetic-global-oauth")
	t.Setenv("CLAUDE_CONFIG_DIR", "/synthetic/global/config")
	t.Setenv("CUSTOM_SECRET", "synthetic-private")
	dir := t.TempDir()
	env := claudeControlEnvironment(dir)
	joined := strings.Join(env, "\n")
	for _, secret := range []string{"synthetic-global-model", "synthetic-global-oauth", "/synthetic/global/config", "synthetic-private"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("inherited unrelated identity %q", secret)
		}
	}
	if !strings.Contains(joined, "CLAUDE_CONFIG_DIR="+filepath.Join(dir, "config")) || !strings.Contains(joined, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+filepath.Join(dir, "config")) || !strings.Contains(joined, "HOME="+claudeNativeHome(dir)) {
		t.Fatal("missing isolated directories")
	}
}

// The fake executable is this test binary, never a user-installed CLI.
func TestClaudeControlHelper(t *testing.T) {
	helper := false
	for _, arg := range os.Args {
		if arg == "--claude-native-control-helper" {
			helper = true
		}
	}
	if !helper {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var message struct {
			ID      string                     `json:"request_id"`
			Request map[string]json.RawMessage `json:"request"`
		}
		if json.Unmarshal(scanner.Bytes(), &message) != nil {
			os.Exit(2)
		}
		var subtype string
		_ = json.Unmarshal(message.Request["subtype"], &subtype)
		var result any = map[string]any{}
		errorText := ""
		switch subtype {
		case "initialize":
		case "stall":
			continue
		case "mcp_authenticate":
			result = map[string]any{"authUrl": "https://www.figma.com/oauth/mcp?state=synthetic-state", "callbackExpected": true}
		case "mcp_oauth_callback_url":
			var callback string
			_ = json.Unmarshal(message.Request["callbackUrl"], &callback)
			if !strings.Contains(callback, "state=synthetic-state") {
				errorText = "synthetic-private-token must not escape in raw error"
			}
		case "mcp_call":
			var tool string
			_ = json.Unmarshal(message.Request["tool"], &tool)
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": tool}}}
			if tool == "mcp__figma__whoami" {
				result = map[string]any{"content": tool, "structuredContent": map[string]string{"tool": tool}, "isError": true}
			}
		default:
			errorText = "unsupported request"
		}
		response := map[string]any{"subtype": "success", "request_id": message.ID, "response": result}
		if errorText != "" {
			response = map[string]any{"subtype": "error", "request_id": message.ID, "error": errorText}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "control_response", "response": response})
	}
	os.Exit(0)
}

func TestClaudeNativeControlLoginCallbackAndToolCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestClaudeControlHelper$", "--", "--claude-native-control-helper")
	rpc, err := startClaudeControl(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer rpc.Close()
	client := &claudeAccountClient{app: adapters["figma"], rpc: rpc}
	if err = rpc.request(ctx, map[string]any{"subtype": "initialize"}, nil); err != nil {
		t.Fatal(err)
	}
	login, err := client.Login(ctx, "http://127.0.0.1:1234/callback")
	if err != nil || !strings.HasPrefix(login.AuthorizationURL, "https://www.figma.com/oauth/mcp") {
		t.Fatalf("login: %v", err)
	}
	if err = client.CompleteLogin(ctx, "http://127.0.0.1:1234/callback?code=synthetic&state=wrong"); err == nil || err.Error() != "native_request_failed" {
		t.Fatalf("unsafe callback error: %v", err)
	}
	if err = client.CompleteLogin(ctx, "http://127.0.0.1:1234/callback?code=synthetic&state=synthetic-state"); err != nil {
		t.Fatal(err)
	}
	result, err := client.CallTool(ctx, "whoami", json.RawMessage(`{}`))
	var reply struct {
		Content           []struct{ Type, Text string }
		StructuredContent struct{ Tool string }
		IsError           bool
	}
	if err != nil || json.Unmarshal(result, &reply) != nil || len(reply.Content) != 1 || reply.Content[0].Type != "text" ||
		reply.Content[0].Text != "mcp__figma__whoami" || reply.StructuredContent.Tool != "mcp__figma__whoami" || !reply.IsError {
		t.Fatalf("tool call: %v", err)
	}
	result, err = client.CallTool(ctx, "get_metadata", json.RawMessage(`{}`))
	if err != nil || json.Unmarshal(result, &reply) != nil || len(reply.Content) != 1 ||
		reply.Content[0].Type != "text" || reply.Content[0].Text != "mcp__figma__get_metadata" {
		t.Fatalf("existing content blocks changed: %v", err)
	}
	if _, err = client.CallTool(ctx, "whoami", json.RawMessage(`not json`)); err == nil {
		t.Fatal("accepted invalid arguments")
	}
}

func TestClaudeControlRequestDeadlineDoesNotCancelLifetime(t *testing.T) {
	lifetime, cancelLifetime := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelLifetime()
	cmd := exec.CommandContext(lifetime, os.Args[0], "-test.run=^TestClaudeControlHelper$", "--", "--claude-native-control-helper")
	rpc, err := startClaudeControl(lifetime, cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer rpc.Close()
	short, cancelShort := context.WithTimeout(lifetime, 30*time.Millisecond)
	defer cancelShort()
	if err = rpc.request(short, map[string]any{"subtype": "stall"}, nil); err == nil || err.Error() != "native_request_expired" {
		t.Fatalf("request did not expire safely: %v", err)
	}
	if err = rpc.request(lifetime, map[string]any{"subtype": "initialize"}, nil); err != nil {
		t.Fatalf("request timeout killed the native lifetime: %v", err)
	}
}

func TestClaudeNativeCredentialsReadableAfterClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestClaudeControlHelper$", "--", "--claude-native-control-helper")
	rpc, err := startClaudeControl(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.MkdirAll(filepath.Join(dir, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"mcpOAuth":{"figma|synthetic":{"serverName":"figma","serverUrl":"https://mcp.figma.com/mcp","accessToken":"synthetic-access"}}}`)
	if err = atomicWrite(filepath.Join(dir, "config", ".credentials.json"), raw); err != nil {
		t.Fatal(err)
	}
	client := &claudeAccountClient{app: adapters["figma"], dir: dir, rpc: rpc}
	client.Close()
	if _, err = client.Credentials(); err != nil {
		t.Fatalf("closed client lost final credentials: %v", err)
	}
}

func TestClaudeCatalogPendingAuthorizationDoesNotReconnect(t *testing.T) {
	// An unapproved login has no token yet. A catalog poll must not touch
	// native reconnect (which could replace the in-progress OAuth transport).
	client := &claudeAccountClient{app: adapters["figma"], dir: t.TempDir()}
	if _, err := client.Catalog(context.Background()); err == nil || err.Error() != "reauthorization_required" {
		t.Fatalf("unexpected pending authorization status: %v", err)
	}
}

func TestClaudeCredentialsRejectUnconfirmedProcessCleanup(t *testing.T) {
	client := &claudeAccountClient{app: adapters["figma"], dir: t.TempDir(), rpc: &claudeControl{closeErr: errors.New("native_process_cleanup_failed")}}
	if raw, err := client.Credentials(); err == nil || err.Error() != "credential_recovery_required" || len(raw) != 0 {
		t.Fatalf("published credentials without confirmed writer cleanup: %v", err)
	}
}

func TestClaudeMetadataCatalogPaginationAndBoundaries(t *testing.T) {
	for _, mode := range []string{"json", "sse", "duplicate", "cursor-cycle", "auth", "redirect", "schema"} {
		t.Run(mode, func(t *testing.T) {
			var methods []string
			var methodsMu sync.Mutex
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer synthetic-access" {
					t.Error("missing account-scoped authorization")
				}
				var request struct {
					ID     int                        `json:"id"`
					Method string                     `json:"method"`
					Params map[string]json.RawMessage `json:"params"`
				}
				_ = json.NewDecoder(r.Body).Decode(&request)
				methodsMu.Lock()
				methods = append(methods, request.Method)
				methodsMu.Unlock()
				if mode == "auth" {
					w.WriteHeader(401)
					return
				}
				if mode == "redirect" {
					http.Redirect(w, r, "https://example.invalid/secret", 307)
					return
				}
				var result any
				switch request.Method {
				case "initialize":
					result = map[string]any{"protocolVersion": "2025-03-26"}
					w.Header().Set("Mcp-Session-Id", "synthetic-session")
				case "notifications/initialized":
					w.WriteHeader(202)
					return
				case "tools/list":
					if r.Header.Get("Mcp-Session-Id") != "synthetic-session" {
						t.Error("session was not retained")
					}
					name, next := "alpha", "next-page"
					if len(request.Params["cursor"]) > 0 {
						name, next = "beta", ""
						if mode == "duplicate" {
							name = "alpha"
						}
						if mode == "cursor-cycle" {
							next = "next-page"
						}
					}
					var schema any = map[string]any{"type": "object", "properties": map[string]any{"message": map[string]string{"type": "string"}}}
					if mode == "schema" {
						schema = []string{"invalid"}
					}
					result = map[string]any{"tools": []any{map[string]any{"name": name, "description": "Synthetic " + name, "inputSchema": schema}}, "nextCursor": next}
				default:
					t.Errorf("unexpected RPC method %s", request.Method)
				}
				reply := map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}
				if mode == "sse" {
					raw, _ := json.Marshal(reply)
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "event: message\ndata: %s\n\n", raw)
				} else {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(reply)
				}
			}))
			defer server.Close()
			certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
			ca := filepath.Join(t.TempDir(), "ca.pem")
			if err := os.WriteFile(ca, certificate, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv(remotemcp.DevOriginsEnv, server.URL)
			t.Setenv(remotemcp.DevCAEnv, ca)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result, err := claudeSchemaCatalog(ctx, server.URL+"/mcp", "synthetic-access")
			if mode != "json" && mode != "sse" {
				if err == nil {
					t.Fatal("accepted invalid metadata boundary")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Tools) != 2 || result.Tools[0].Name != "alpha" || !strings.Contains(string(result.Tools[0].InputSchema), "properties") {
				t.Fatal("missing complete schemas or pagination")
			}
			methodsMu.Lock()
			defer methodsMu.Unlock()
			if !reflect.DeepEqual(methods, []string{"initialize", "notifications/initialized", "tools/list", "tools/list"}) {
				t.Fatalf("unexpected metadata RPCs: %v", methods)
			}
		})
	}
}

func TestClaudeMetadataRejectsWrongRPCResponseID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 99, "result": map[string]any{}})
	}))
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	session := ""
	if err := claudeMetadataRequest(context.Background(), server.Client(), endpoint, "synthetic", &session, "2025-03-26", 1, "initialize", map[string]any{}, nil); err == nil {
		t.Fatal("accepted unrelated RPC response")
	}
}

func TestClaudeOpenRejectsSymlinkScratch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires privilege on Windows")
	}
	dir, target := t.TempDir(), t.TempDir()
	if err := os.Symlink(target, filepath.Join(dir, "config")); err != nil {
		t.Fatal(err)
	}
	_, err := (claudeAccountDriver{}).Open(context.Background(), "/synthetic/missing-cli", dir, adapters["figma"], nil)
	if err == nil || err.Error() != "native_home_unavailable" {
		t.Fatalf("accepted symlink scratch: %v", err)
	}
}
