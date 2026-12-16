package taskbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func boundConfig(t *testing.T, handler http.HandlerFunc) (*Config, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	root := t.TempDir()
	taskEnvironment(t, root)
	cleanup, err := Write(root, testIdentity, map[string]string{"figma": server.URL + testCapability})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	config, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return config, server
}
func TestTaskBrokerRequestsAndNativeToolErrors(t *testing.T) {
	var methods []string
	config, _ := boundConfig(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != testCapability || r.Method != "POST" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect broker transport or inherited owner authorization")
		}
		var request struct {
			Version string          `json:"jsonrpc"`
			ID      int             `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		methods = append(methods, request.Method)
		if request.ID != 1 || request.Version != "2.0" {
			t.Error("invalid RPC envelope")
		}
		if request.Method == "tools/list" {
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"whoami","inputSchema":{"type":"object","properties":{}}}]}}`)
			return
		}
		var params struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if json.Unmarshal(request.Params, &params) != nil || params.Name != "whoami" || params.Arguments["nonce"] != "proof" {
			t.Error("tool arguments were not preserved")
		}
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"isError":true,"content":[{"type":"text","text":"native tool failure"}]}}`)
	})
	tools, err := config.Tools(context.Background(), "figma")
	if err != nil || !strings.Contains(string(tools), `"inputSchema"`) {
		t.Fatal("tool schemas were lost")
	}
	result, err := config.Call(context.Background(), "figma", "whoami", json.RawMessage(`{"nonce":"proof"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(result), PrivateResultMarker) {
		t.Fatal("transport changed the native result")
	}
	var native struct {
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(result, &native) != nil || !native.IsError {
		t.Fatal("native tool error was hidden")
	}
	if strings.Join(methods, ",") != "tools/list,tools/call" {
		t.Fatalf("unexpected RPC methods: %v", methods)
	}
}
func TestTaskBrokerRefusesUnboundAppsAndInvalidArgumentsBeforeHTTP(t *testing.T) {
	var calls atomic.Int32
	config, _ := boundConfig(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	if _, err := config.Tools(context.Background(), "other-app"); err == nil {
		t.Fatal("unbound app was requested")
	}
	for _, raw := range []string{"[]", "null", "true", "{} {}", `{"value":"` + strings.Repeat("x", MaxArgumentsBytes) + `"}`} {
		if _, err := config.Call(context.Background(), "figma", "whoami", json.RawMessage(raw)); err == nil {
			t.Fatal("invalid arguments were forwarded")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("rejected request reached the broker")
	}
}
func TestTaskBrokerNeverFollowsRedirects(t *testing.T) {
	var followups atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followups.Add(1) }))
	defer destination.Close()
	config, _ := boundConfig(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL+testCapability, http.StatusTemporaryRedirect)
	})
	_, err := config.Tools(context.Background(), "figma")
	if err == nil || strings.Contains(err.Error(), testCapability) || followups.Load() != 0 {
		t.Fatal("redirect was followed or capability appeared in error")
	}
}
func TestTaskBrokerReportsExpiredEndpointWithoutCapability(t *testing.T) {
	config, server := boundConfig(t, func(http.ResponseWriter, *http.Request) {})
	server.Close()
	_, err := config.Tools(context.Background(), "figma")
	if err == nil || strings.Contains(err.Error(), testCapability) || strings.Contains(err.Error(), server.URL) {
		t.Fatal("expired endpoint error leaked its capability")
	}
}
func TestTaskBrokerSanitizesProtocolErrorsAndBoundsResponses(t *testing.T) {
	for _, response := range []string{`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"secret-capability-` + testCapability + `"}}`, `{"jsonrpc":"2.0","id":2,"result":{}}`, `{"jsonrpc":"2.0","id":1,"result":null}`, "not json", strings.Repeat("x", maxResponseBytes+1)} {
		config, _ := boundConfig(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, response) })
		_, err := config.Tools(context.Background(), "figma")
		if err == nil || strings.Contains(err.Error(), testCapability) {
			t.Fatal("invalid broker response accepted or leaked")
		}
	}
}

func TestTaskBrokerUsesLocalRecoveryHints(t *testing.T) {
	for _, test := range []struct {
		code int
		want string
	}{
		{ToolTimeoutCode, ToolTimeoutMessage},
		{ToolReconnectCode, ToolReconnectMessage},
	} {
		config, _ := boundConfig(t, func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"error":{"code":%d,"message":"%s"}}`, test.code, testCapability)
		})
		_, err := config.Call(context.Background(), "figma", "whoami", json.RawMessage(`{}`))
		if err == nil || err.Error() != test.want {
			t.Fatalf("missing sanitized recovery message for %d", test.code)
		}
	}
}
