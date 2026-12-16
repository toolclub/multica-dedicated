//go:build agentintegration

package appsruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func claudeIntegrationExecutable(t *testing.T) string {
	t.Helper()
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to run the isolated native probe")
	}
	executable := os.Getenv("MULTICA_TEST_CLAUDE_EXECUTABLE")
	if executable == "" || !filepath.IsAbs(executable) {
		t.Skip("provide the explicit installed executable in MULTICA_TEST_CLAUDE_EXECUTABLE")
	}
	if _, err := os.Stat(executable); err != nil {
		t.Fatal("explicit Claude executable is unavailable")
	}
	return executable
}

// Admission uses a new isolated home and never asks a user to authorize the
// transient probe. The product OAuth flow owns the eventual user grant.
func TestClaudeNativeControlAdmission(t *testing.T) {
	executable := claudeIntegrationExecutable(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := (claudeAccountDriver{}).Open(ctx, executable, t.TempDir(), adapters["figma"], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	login, err := client.Login(ctx, "http://127.0.0.1:18278/callback")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(login.AuthorizationURL)
	if err != nil {
		t.Fatal("invalid native authorization URL")
	}
	query := parsed.Query()
	if parsed.Scheme != "https" || parsed.Host != "www.figma.com" || parsed.Path != "/oauth/mcp" || query.Get("code_challenge_method") != "S256" || query.Get("state") == "" || query.Get("client_id") == "" || query.Get("redirect_uri") != "http://127.0.0.1:18278/callback" {
		t.Fatal("native Figma client registration or requested callback was not accepted")
	}
	if err = client.CompleteLogin(ctx, "http://127.0.0.1:18278/callback?code=synthetic&state=wrong"); err == nil {
		t.Fatal("native client accepted unrelated callback state")
	}
	if _, err = client.Credentials(); err == nil {
		t.Fatal("unapproved probe unexpectedly created an authorized grant")
	}
}

func TestClaudeNativeControlSyntheticCatalogAndTool(t *testing.T) {
	executable := claudeIntegrationExecutable(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(400)
			return
		}
		var result any = map[string]any{}
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "synthetic-probe", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "synthetic_echo", "description": "Synthetic echo schema", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"message": map[string]string{"type": "string"}}}}}}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "synthetic result " + request.Params.Name}}}
		}
		if len(request.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer server.Close()
	t.Setenv(remotemcp.DevOriginsEnv, server.URL)
	app := adapter{server: "probe", endpoint: server.URL + "/mcp"}
	credentials, _ := json.Marshal(map[string]any{"mcpOAuth": map[string]any{"probe|synthetic": map[string]string{"serverName": "probe", "serverUrl": app.endpoint, "accessToken": "synthetic-token"}}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := (claudeAccountDriver{}).Open(ctx, executable, t.TempDir(), app, credentials)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	catalog, err := client.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Tools) != 1 || catalog.Tools[0].Name != "synthetic_echo" || !strings.Contains(string(catalog.Tools[0].InputSchema), "message") {
		t.Fatal("native-refreshed full catalog schema is incomplete")
	}
	result, err := client.CallTool(ctx, "synthetic_echo", json.RawMessage(`{"message":"synthetic"}`))
	if err != nil || !strings.Contains(string(result), "synthetic result synthetic_echo") {
		t.Fatalf("native tool call failed: %v", err)
	}
	client.Close()
	if _, err = client.Credentials(); err != nil {
		t.Fatal("credentials are not readable after native writer exit")
	}
}

func TestClaudeNativeOAuthRestoreAndRefresh(t *testing.T) {
	executable := claudeIntegrationExecutable(t)
	var stateMu sync.Mutex
	currentToken, refreshes := "synthetic-initial-access", 0
	var origin string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "oauth-protected-resource"):
			_ = json.NewEncoder(w).Encode(map[string]any{"resource": origin + "/mcp", "authorization_servers": []string{origin}, "scopes_supported": []string{"mcp:connect"}})
		case strings.Contains(r.URL.Path, "oauth-authorization-server") || strings.Contains(r.URL.Path, "openid-configuration"):
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": origin, "authorization_endpoint": origin + "/authorize", "token_endpoint": origin + "/token", "registration_endpoint": origin + "/register", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}})
		case r.URL.Path == "/register":
			var request map[string]any
			_ = json.NewDecoder(r.Body).Decode(&request)
			request["client_id"] = "synthetic-registered-client"
			request["token_endpoint_auth_method"] = "none"
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(request)
		case r.URL.Path == "/token":
			_ = r.ParseForm()
			stateMu.Lock()
			if r.Form.Get("grant_type") == "refresh_token" {
				refreshes++
				currentToken = "synthetic-refreshed-access"
			}
			access := currentToken
			stateMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "refresh_token": "synthetic-refresh", "token_type": "Bearer", "expires_in": 3600, "scope": "mcp:connect"})
		case r.URL.Path == "/mcp":
			stateMu.Lock()
			valid := r.Header.Get("Authorization") == "Bearer "+currentToken
			stateMu.Unlock()
			if !valid {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+origin+`/.well-known/oauth-protected-resource/mcp"`)
				w.WriteHeader(401)
				return
			}
			if r.Method != http.MethodPost {
				w.WriteHeader(405)
				return
			}
			var request struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			if len(request.ID) == 0 {
				w.WriteHeader(202)
				return
			}
			var result any = map[string]any{}
			if request.Method == "initialize" {
				result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "synthetic-oauth", "version": "1"}}
			}
			if request.Method == "tools/list" {
				result = map[string]any{"tools": []any{map[string]any{"name": "synthetic_echo", "description": "Synthetic OAuth tool", "inputSchema": map[string]any{"type": "object"}}}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	origin = server.URL
	t.Setenv(remotemcp.DevOriginsEnv, origin)
	app := adapter{server: "probe", endpoint: origin + "/mcp"}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := (claudeAccountDriver{}).Open(ctx, executable, t.TempDir(), app, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	login, err := client.Login(ctx, "http://127.0.0.1:18278/callback")
	if err != nil {
		t.Fatal(err)
	}
	authorization, err := url.Parse(login.AuthorizationURL)
	if err != nil {
		t.Fatal("invalid synthetic authorization URL")
	}
	query := authorization.Query()
	callback := query.Get("redirect_uri") + "?" + url.Values{"code": []string{"synthetic-code"}, "state": []string{query.Get("state")}, "iss": []string{origin}}.Encode()
	if err = client.CompleteLogin(ctx, callback); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Catalog(ctx); err != nil {
		t.Fatal(err)
	}
	client.Close()
	credentials, err := client.Credentials()
	if err != nil {
		t.Fatal(err)
	}
	var store map[string]map[string]map[string]any
	if json.Unmarshal(credentials, &store) != nil {
		t.Fatal("invalid scoped credential export")
	}
	for _, entry := range store["mcpOAuth"] {
		entry["expiresAt"] = time.Now().Add(-time.Minute).UnixMilli()
	}
	expired, _ := json.Marshal(store)
	restored, err := (claudeAccountDriver{}).Open(ctx, executable, t.TempDir(), app, expired)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err = restored.Catalog(ctx); err != nil {
		t.Fatal(err)
	}
	restored.Close()
	updated, err := restored.Credentials()
	if err != nil {
		t.Fatal(err)
	}
	stateMu.Lock()
	count := refreshes
	stateMu.Unlock()
	if count < 1 || !strings.Contains(string(updated), "synthetic-refreshed-access") {
		t.Fatal("native client did not refresh and durably export the restored grant")
	}
}
