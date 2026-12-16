package appsruntime

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

func TestOpencodeNativeControlHelper(t *testing.T) {
	helper := false
	port := ""
	for i, arg := range os.Args {
		if arg == "--opencode-native-control-helper" {
			helper = true
		}
		if arg == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
	if !helper {
		return
	}
	if port == "" {
		os.Exit(2)
	}
	configRaw, err := os.ReadFile(os.Getenv("OPENCODE_CONFIG"))
	if err != nil {
		os.Exit(2)
	}
	var config struct {
		MCP map[string]struct {
			URL   string `json:"url"`
			OAuth struct {
				Redirect string `json:"redirectUri"`
			} `json:"oauth"`
		} `json:"mcp"`
	}
	if json.Unmarshal(configRaw, &config) != nil {
		os.Exit(2)
	}
	const state = "opencode-test-state-0123456789"
	credentialPath := filepath.Join(os.Getenv("XDG_DATA_HOME"), "opencode", "mcp-auth.json")
	var mu sync.Mutex
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "opencode" || password != os.Getenv("OPENCODE_SERVER_PASSWORD") {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		respond := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		if r.URL.Path == "/global/health" {
			respond(map[string]any{"healthy": true})
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/mcp/figma/auth":
			query := url.Values{"client_id": {"opencode-own-client"}, "state": {state}, "resource": {config.MCP["figma"].URL}, "redirect_uri": {config.MCP["figma"].OAuth.Redirect}}
			respond(map[string]string{"authorizationUrl": "https://www.figma.com/oauth/mcp?" + query.Encode(), "oauthState": state})
		case "/mcp/figma/auth/callback":
			var body struct {
				Code string `json:"code"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Code != "synthetic-code" {
				w.WriteHeader(400)
				respond(map[string]any{"error": "synthetic-private-data"})
				return
			}
			_ = writeJSON(credentialPath, opencodeTestCredentials(config.MCP["figma"].URL, "authorized", 0))
			respond(map[string]string{"status": "connected"})
		case "/mcp/figma/connect":
			counterPath := filepath.Join(os.Getenv("XDG_STATE_HOME"), "connect-count")
			countRaw, _ := os.ReadFile(counterPath)
			count, _ := strconv.Atoi(string(countRaw))
			_ = os.WriteFile(counterPath, []byte(strconv.Itoa(count+1)), 0o600)
			var stored map[string]struct {
				Counter int `json:"counter"`
				Tokens  struct {
					Access string `json:"accessToken"`
				} `json:"tokens"`
			}
			if readPrivateJSON(credentialPath, &stored) == nil && stored["figma"].Tokens.Access != "" {
				counter := stored["figma"].Counter + 1
				_ = writeJSON(credentialPath, opencodeTestCredentials(config.MCP["figma"].URL, "native-access-"+strconv.Itoa(counter), counter))
			}
			respond(true)
		case "/mcp":
			status := "needs_auth"
			if _, err := os.Stat(credentialPath); err == nil {
				status = "connected"
			}
			respond(map[string]any{"figma": map[string]string{"status": status}})
		default:
			w.WriteHeader(404)
			respond(map[string]string{"error": "not found"})
		}
	})
	if err := http.ListenAndServe("127.0.0.1:"+port, handler); err != nil {
		os.Exit(2)
	}
}

func TestOpencodeCatalogPendingAuthorizationDoesNotReconnectOrReplacePKCE(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := (opencodeAccountDriver{}).Open(ctx, opencodeTestExecutable(t), t.TempDir(), adapters["figma"], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err = client.Login(ctx, "http://127.0.0.1:18278/callback"); err != nil {
		t.Fatal(err)
	}
	c := client.(*opencodeAccountClient)
	storePath := filepath.Join(c.dir, "data", "opencode", "mcp-auth.json")
	pending := map[string]any{"figma": map[string]any{"serverUrl": c.app.endpoint, "oauthState": "original-state", "codeVerifier": "original-pkce-verifier"}}
	if err = writeJSON(storePath, pending); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err = client.Catalog(ctx); err == nil || err.Error() != "reauthorization_required" {
			t.Fatalf("pending poll did not wait for the grant: %v", err)
		}
	}
	after, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("catalog polling changed the pending native OAuth state")
	}
	if _, err = os.Stat(filepath.Join(c.dir, "state", "connect-count")); !os.IsNotExist(err) {
		t.Fatal("catalog polling invoked native connect during pending OAuth")
	}
	// A token imported from another client is not proof that this login finished.
	foreign := opencodeTestCredentials(c.app.endpoint, "foreign-access", 0)
	if err = writeJSON(storePath, foreign); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Catalog(ctx); err == nil || err.Error() != "reauthorization_required" {
		t.Fatalf("pending login adopted another client's grant: %v", err)
	}
}

func opencodeTestExecutable(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("native OpenCode sidecar is currently Linux-only")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	wrapper := filepath.Join(t.TempDir(), "opencode-test-helper")
	script := "#!/bin/sh\nexec " + quote(executable) + " -test.run='^TestOpencodeNativeControlHelper$' -- --opencode-native-control-helper \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

func opencodeTestCredentials(endpoint, access string, counter int) map[string]any {
	return map[string]any{"figma": map[string]any{"serverUrl": endpoint, "counter": counter, "clientInfo": map[string]string{"clientId": "native-opencode", "clientSecret": "synthetic-client-secret"}, "tokens": map[string]any{"accessToken": access, "refreshToken": "native-refresh-" + strconv.Itoa(counter), "expiresAt": time.Now().Add(time.Hour).Unix()}}}
}

func TestOpencodeCredentialScopeAndEnvironment(t *testing.T) {
	app := adapters["figma"]
	raw, _ := json.Marshal(opencodeTestCredentials(app.endpoint, "private-access", 0))
	var expanded map[string]any
	_ = json.Unmarshal(raw, &expanded)
	expanded["openai"] = map[string]string{"apiKey": "unrelated-model-secret"}
	expanded["figma"].(map[string]any)["oauthState"] = "transient-state"
	expanded["figma"].(map[string]any)["codeVerifier"] = "transient-verifier"
	raw, _ = json.Marshal(expanded)
	clean, token, err := opencodeCredentialData(raw, app, true)
	if err != nil || token != "private-access" || strings.Contains(string(clean), "unrelated-model-secret") || strings.Contains(string(clean), "transient-") {
		t.Fatalf("credential scope failed: %v", err)
	}
	t.Setenv("HOME", "/synthetic/global/home")
	t.Setenv("OPENAI_API_KEY", "global-model-secret")
	t.Setenv("OPENCODE_AUTH_JSON", "global-provider-secret")
	t.Setenv("CUSTOM_SECRET", "global-custom-secret")
	t.Setenv("Path", "synthetic-native-path")
	t.Setenv("Systemroot", "synthetic-windows-root")
	t.Setenv("APPDATA", "/synthetic/global/appdata")
	t.Setenv("LOCALAPPDATA", "/synthetic/global/localappdata")
	t.Setenv("TEMP", "/synthetic/global/temp")
	dir := t.TempDir()
	env := strings.Join(opencodeControlEnvironment(dir, "ipc-password"), "\n")
	for _, unexpected := range []string{"/synthetic/global/home", "global-model-secret", "global-provider-secret", "global-custom-secret", "/synthetic/global/appdata", "/synthetic/global/localappdata", "/synthetic/global/temp"} {
		if strings.Contains(env, unexpected) {
			t.Fatal("unrelated model/user environment entered OAuth sidecar")
		}
	}
	for _, expected := range []string{"HOME=" + filepath.Join(dir, "home"), "USERPROFILE=" + filepath.Join(dir, "home"), "XDG_DATA_HOME=" + filepath.Join(dir, "data"), "APPDATA=" + filepath.Join(dir, "config"), "LOCALAPPDATA=" + filepath.Join(dir, "data"), "TMP=" + filepath.Join(dir, "tmp"), "TEMP=" + filepath.Join(dir, "tmp"), "synthetic-native-path", "synthetic-windows-root"} {
		if !strings.Contains(env, expected) {
			t.Fatal("missing isolated sidecar environment")
		}
	}
	bad := opencodeTestCredentials("https://other.example/mcp", "private-access", 0)
	badRaw, _ := json.Marshal(bad)
	if _, _, err = opencodeCredentialData(badRaw, app, true); err == nil {
		t.Fatal("accepted another endpoint's credentials")
	}
}

func TestOpencodeNativeLoginCallbackAndConcurrentPortIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	executable := opencodeTestExecutable(t)
	first, err := (opencodeAccountDriver{}).Open(ctx, executable, t.TempDir(), adapters["figma"], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := (opencodeAccountDriver{}).Open(ctx, executable, t.TempDir(), adapters["figma"], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	a, err := first.Login(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := second.Login(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	aURL, _ := url.Parse(a.AuthorizationURL)
	bURL, _ := url.Parse(b.AuthorizationURL)
	aRedirect, _ := url.Parse(aURL.Query().Get("redirect_uri"))
	bRedirect, _ := url.Parse(bURL.Query().Get("redirect_uri"))
	if aRedirect.Path != "/callback" || aRedirect.Host == bRedirect.Host {
		t.Fatal("native helpers reused the fixed callback port or rejected root recovery path")
	}
	callback := aRedirect.String() + "?" + url.Values{"code": {"synthetic-code"}, "state": {"wrong"}}.Encode()
	if err = first.CompleteLogin(ctx, callback); err == nil {
		t.Fatal("accepted a different OAuth state")
	}
	callback = aRedirect.String() + "?" + url.Values{"code": {"synthetic-code"}, "state": {aURL.Query().Get("state")}, "iss": {"https://api.figma.com"}}.Encode()
	if err = first.CompleteLogin(ctx, callback); err != nil {
		t.Fatal(err)
	}
	first.Close()
	raw, err := first.Credentials()
	if err != nil || !strings.Contains(string(raw), "authorized") {
		t.Fatalf("native credentials were not retained after writer exit: %v", err)
	}
	if _, err = second.Credentials(); err == nil {
		t.Fatal("one helper received the other's grant")
	}
}

func TestOpencodePrivateMCPMetadataCallsAndNativeRefresh(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	seen := []string{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(400)
			return
		}
		if request.Method == "notifications/initialized" {
			w.WriteHeader(202)
			return
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26"}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "whoami", "description": "Connected account", "inputSchema": map[string]any{"type": "object"}}}}
		case "resources/list":
			result = map[string]any{"resources": []any{map[string]string{"uri": "test:resource"}}}
		case "tools/call":
			mu.Lock()
			calls++
			seen = append(seen, r.Header.Get("Authorization"))
			attempt := calls
			mu.Unlock()
			if attempt == 1 {
				w.WriteHeader(401)
				return
			}
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "synthetic tool completed"}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer server.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(remotemcp.DevOriginsEnv, server.URL)
	t.Setenv(remotemcp.DevCAEnv, ca)
	app := adapters["figma"]
	app.endpoint = server.URL + "/mcp"
	raw, _ := json.Marshal(opencodeTestCredentials(app.endpoint, "initial", 0))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := (opencodeAccountDriver{}).Open(ctx, opencodeTestExecutable(t), t.TempDir(), app, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	catalog, err := client.Catalog(ctx)
	if err != nil || len(catalog.Tools) != 1 || catalog.ResourceCount != 1 {
		t.Fatalf("metadata failed: %#v, %v", catalog, err)
	}
	output, err := client.CallTool(ctx, "whoami", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(string(output), "synthetic tool completed") {
		t.Fatalf("native grant call failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 || seen[0] != "Bearer native-access-1" || seen[1] != "Bearer native-access-2" {
		t.Fatalf("401 did not refresh through native client: calls=%d", calls)
	}
	client.Close()
	credentials, err := client.Credentials()
	if err != nil || !strings.Contains(string(credentials), "native-refresh-2") {
		t.Fatal("latest native refresh store was not exported")
	}
}

func TestOpencodeCredentialsFailClosedAfterIncompleteProcessCleanup(t *testing.T) {
	raw, _ := json.Marshal(opencodeTestCredentials(adapters["figma"].endpoint, "valid", 0))
	client, err := (opencodeAccountDriver{}).Open(context.Background(), "/missing/test-cli", t.TempDir(), adapters["figma"], raw)
	if err != nil {
		t.Fatal(err)
	}
	c := client.(*opencodeAccountClient)
	done := make(chan struct{})
	close(done)
	c.process = &ownedNativeProcess{ctx: context.Background(), cancel: func() {}, done: done, err: errors.New("writer may still exist")}
	c.Close()
	if _, err = c.Credentials(); err == nil || err.Error() != "credential_recovery_required" {
		t.Fatal("published credentials after uncertain writer cleanup")
	}
}

func TestOpencodeOpenRejectsLinkedScratch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink fixture requires local privileges")
	}
	outside := t.TempDir()
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := (opencodeAccountDriver{}).Open(context.Background(), "/missing/test-cli", link, adapters["figma"], nil); err == nil {
		t.Fatal("linked scratch was accepted")
	}
}
