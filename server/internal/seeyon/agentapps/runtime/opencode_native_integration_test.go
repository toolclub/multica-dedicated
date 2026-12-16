//go:build agentintegration

package appsruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func opencodeNativeIntegrationExecutable(t *testing.T) string {
	t.Helper()
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		t.Skip("set MULTICA_RUN_REAL_AGENT_SMOKE=1 to permit native OpenCode and Figma access")
	}
	executable := os.Getenv("MULTICA_OPENCODE_EXECUTABLE")
	if executable == "" {
		t.Fatal("set MULTICA_OPENCODE_EXECUTABLE to the intended native OpenCode binary")
	}
	return executable
}

func TestNativeOpencodeAuthorizationProtocol(t *testing.T) {
	executable := opencodeNativeIntegrationExecutable(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := (opencodeAccountDriver{}).Open(ctx, executable, t.TempDir(), adapters["figma"], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	redirect := "http://127.0.0.1:18278/callback"
	login, err := client.Login(ctx, redirect)
	if err != nil {
		t.Fatalf("native OpenCode OAuth protocol failed: %v", err)
	}
	if _, _, err := validateAuthorizationURL(login.AuthorizationURL, adapters["figma"], redirect); err != nil {
		t.Fatal("native OpenCode did not return the selected Figma callback")
	}
	t.Log("native OpenCode DCR produced a validated Figma authorization URL")
}

func TestNativeOpencodeConcurrentCallbackIsolation(t *testing.T) {
	executable := opencodeNativeIntegrationExecutable(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	clients := make([]nativeAccountClient, 2)
	for i := range clients {
		client, err := (opencodeAccountDriver{}).Open(ctx, executable, t.TempDir(), adapters["figma"], nil)
		if err != nil {
			t.Fatal(err)
		}
		clients[i] = client
		defer client.Close()
	}
	var wait sync.WaitGroup
	results := make([]nativeLogin, 2)
	failures := make([]error, 2)
	for i := range clients {
		wait.Add(1)
		go func(i int) { defer wait.Done(); results[i], failures[i] = clients[i].Login(ctx, "") }(i)
	}
	wait.Wait()
	redirects := []string{}
	for i := range results {
		if failures[i] != nil {
			t.Fatalf("native helper %d failed: %v", i, failures[i])
		}
		authorization, _ := url.Parse(results[i].AuthorizationURL)
		redirect := authorization.Query().Get("redirect_uri")
		if _, _, err := validateAuthorizationURL(results[i].AuthorizationURL, adapters["figma"], ""); err != nil {
			t.Fatal("native fallback callback was invalid")
		}
		redirects = append(redirects, redirect)
	}
	if redirects[0] == redirects[1] {
		t.Fatal("parallel native helpers reused a callback listener")
	}
	t.Log("two native OpenCode helpers registered independent root loopback callbacks")
}

func TestNativeOpencodePendingCatalogPreservesPKCE(t *testing.T) {
	executable := opencodeNativeIntegrationExecutable(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	client, err := (opencodeAccountDriver{}).Open(ctx, executable, dir, adapters["figma"], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err = client.Login(ctx, "http://127.0.0.1:18278/callback"); err != nil {
		t.Fatalf("native pending login failed: %v", err)
	}
	path := filepath.Join(dir, "data", "opencode", "mcp-auth.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("native PKCE state was unavailable")
	}
	for i := 0; i < 3; i++ {
		if _, err = client.Catalog(ctx); err == nil || err.Error() != "reauthorization_required" {
			t.Fatalf("pending native catalog did not wait: %v", err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("native PKCE state disappeared")
	}
	if !bytes.Equal(before, after) {
		t.Fatal("native catalog polling changed the original authorization's PKCE state")
	}
	t.Log("fresh native OpenCode login survived repeated catalog polls without changing PKCE state")
}

func TestNativeOpencodeStoredAccountReadOnly(t *testing.T) {
	executable := opencodeNativeIntegrationExecutable(t)
	path := os.Getenv("MULTICA_OPENCODE_NATIVE_STORE")
	if path == "" {
		t.Fatal("set MULTICA_OPENCODE_NATIVE_STORE to an explicitly authorized OpenCode MCP store")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("authorized native store was unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := (opencodeAccountDriver{}).Open(ctx, executable, t.TempDir(), adapters["figma"], json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	catalog, err := client.Catalog(ctx)
	if err != nil {
		t.Fatalf("native account catalog failed: %v", err)
	}
	result, err := client.CallTool(ctx, "whoami", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("native authorized whoami failed: %v", err)
	}
	var status struct {
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(result, &status) != nil || status.IsError {
		t.Fatal("official whoami returned a tool error")
	}
	t.Logf("native OpenCode Figma tools=%d resources=%d; whoami completed", len(catalog.Tools), catalog.ResourceCount)
}

// The native client refreshes a synthetic expired grant and persists it under
// each isolated XDG root. No user account or model provider is accessed.
func TestNativeOpencodeCredentialRestoreAndRefresh(t *testing.T) {
	executable := opencodeNativeIntegrationExecutable(t)
	var refreshes atomic.Int32
	var origin string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "oauth-protected-resource"):
			_ = json.NewEncoder(w).Encode(map[string]any{"resource": origin + "/mcp", "authorization_servers": []string{origin}})
		case strings.Contains(r.URL.Path, "oauth-authorization-server") || strings.Contains(r.URL.Path, "openid-configuration"):
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": origin, "authorization_endpoint": origin + "/authorize", "token_endpoint": origin + "/token", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "token_endpoint_auth_methods_supported": []string{"none"}})
		case r.URL.Path == "/token":
			_ = r.ParseForm()
			if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "synthetic-refresh" {
				w.WriteHeader(400)
				return
			}
			refreshes.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "synthetic-refreshed-access", "refresh_token": "synthetic-refresh", "token_type": "Bearer", "expires_in": 3600})
		case r.URL.Path == "/mcp":
			if r.Header.Get("Authorization") != "Bearer synthetic-refreshed-access" {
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
			if json.NewDecoder(r.Body).Decode(&request) != nil {
				w.WriteHeader(400)
				return
			}
			if len(request.ID) == 0 {
				w.WriteHeader(202)
				return
			}
			var result any = map[string]any{}
			switch request.Method {
			case "initialize":
				result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "synthetic-opencode", "version": "1"}}
			case "tools/list":
				result = map[string]any{"tools": []any{map[string]any{"name": "synthetic_echo", "inputSchema": map[string]any{"type": "object"}}}}
			case "resources/list":
				result = map[string]any{"resources": []any{}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	origin = server.URL
	t.Setenv(remotemcp.DevOriginsEnv, origin)
	app := adapters["figma"]
	app.endpoint = origin + "/mcp"
	stored := map[string]any{"figma": map[string]any{"serverUrl": app.endpoint, "clientInfo": map[string]any{"clientId": "synthetic-opencode"}, "tokens": map[string]any{"accessToken": "synthetic-expired-access", "refreshToken": "synthetic-refresh", "expiresAt": time.Now().Add(-time.Minute).Unix()}}}
	credentials, _ := json.Marshal(stored)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for attempt := 0; attempt < 2; attempt++ {
		client, err := (opencodeAccountDriver{}).Open(ctx, executable, t.TempDir(), app, credentials)
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := client.Catalog(ctx)
		client.Close()
		if err != nil || len(catalog.Tools) != 1 {
			t.Fatalf("restored native catalog failed on attempt %d: %v", attempt, err)
		}
		credentials, err = client.Credentials()
		if err != nil || !strings.Contains(string(credentials), "synthetic-refreshed-access") {
			t.Fatal("native refreshed credentials were not exported")
		}
	}
	if refreshes.Load() != 1 {
		t.Fatalf("expected one native refresh followed by durable reuse, got %d", refreshes.Load())
	}
}
