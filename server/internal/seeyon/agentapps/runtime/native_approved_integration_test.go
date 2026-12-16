//go:build agentintegration

package appsruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// This opt-in test requires browser consent and keeps credentials in TempDir.
func TestNativeOpencodeApprovedGrantSurvivesManagerRestart(t *testing.T) {
	testApprovedNativeGrant(t, "opencode", opencodeNativeIntegrationExecutable(t), true)
}

func TestNativeClaudeApprovedGrantSurvivesManagerRestart(t *testing.T) {
	testApprovedNativeGrant(t, "claude", claudeIntegrationExecutable(t), true)
}

func TestNativeCodexManagedApprovedGrantSurvivesManagerRestart(t *testing.T) {
	testApprovedNativeGrant(t, protocol.AgentAppManagedCodex, nativeIntegrationExecutable(t), true)
}

func TestNativeCodexManagedDirectApprovedGrantSurvivesManagerRestart(t *testing.T) {
	testApprovedNativeGrant(t, protocol.AgentAppManagedCodex, nativeIntegrationExecutable(t), false)
}

func testApprovedNativeGrant(t *testing.T, provider, executable string, relay bool) {
	t.Helper()
	urlFile := os.Getenv("MULTICA_FIGMA_APPROVAL_URL_FILE")
	if urlFile == "" {
		t.Skip("provide MULTICA_FIGMA_APPROVAL_URL_FILE for interactive approval")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	callbacks := make(chan string, 1)
	var callbackOrigin string
	callbackServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" && !strings.HasPrefix(r.URL.Path, "/callback/") {
			w.WriteHeader(404)
			return
		}
		select {
		case callbacks <- callbackOrigin + r.URL.RequestURI():
		default:
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<script>history.replaceState(null,"",location.pathname)</script>Multica received the authorization callback.`))
	}))
	defer callbackServer.Close()
	callbackOrigin = callbackServer.URL
	root := t.TempDir()
	manager, err := New(Config{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	command := testCommand()
	command.Provider = "pi"
	command.AuthorizationProvider = provider
	if relay {
		command.OAuthRedirectURI = callbackOrigin + "/callback"
	}
	result := manager.Handle(ctx, command, executable)
	command.Action = "connect_poll"
	for result.Status == "pending" && ctx.Err() == nil {
		time.Sleep(200 * time.Millisecond)
		result = manager.Handle(ctx, command, "")
	}
	if result.Status != "awaiting_authorization" {
		t.Fatalf("authorization start failed: %s (%s)", result.Status, result.ErrorCode)
	}
	if err := os.WriteFile(urlFile, []byte(result.AuthorizationURL), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(urlFile)
	t.Log("Figma authorization URL ready in the selected private file")
	if relay {
		select {
		case callback := <-callbacks:
			command.Action = "connect_callback"
			command.CallbackURL = callback
			result = manager.Handle(ctx, command, "")
		case <-ctx.Done():
			t.Fatal("browser approval timed out")
		}
	}
	command.CallbackURL = ""
	command.Action = "connect_poll"
	for (result.Status == "pending" || result.Status == "awaiting_authorization") && ctx.Err() == nil {
		time.Sleep(200 * time.Millisecond)
		result = manager.Handle(ctx, command, "")
	}
	if result.Status != "connected" || result.GrantID != command.OperationID {
		t.Fatalf("approved grant failed: %s (%s)", result.Status, result.ErrorCode)
	}
	manager.Close()
	restored, err := New(Config{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	command.Action = "catalog"
	catalog := restored.Handle(ctx, command, executable)
	if catalog.Status != "connected" || catalog.GrantID != result.GrantID || len(catalog.Tools) == 0 {
		t.Fatalf("restored native grant failed: %s (%s)", catalog.Status, catalog.ErrorCode)
	}
	t.Logf("approved %s grant persisted, restarted and loaded %d tools", provider, len(catalog.Tools))
}
