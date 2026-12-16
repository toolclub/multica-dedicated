package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNativeCodexSubscriptionRoute(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"OPENAI_BASE_URL", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_AUTHAPI_BASE_URL", "CODEX_CHATGPT_BASE_URL", "CODEX_HOME_PROFILE", "CODEX_ACCESS_TOKEN"} {
		t.Setenv(k, "")
	}
	t.Setenv("CODEX_HOME", home)
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	auth := func(account, subject, refresh string) {
		t.Helper()
		claim, _ := json.Marshal(map[string]any{"https://api.openai.com/auth": map[string]string{"chatgpt_account_id": account, "chatgpt_user_id": subject}})
		raw, _ := json.Marshal(map[string]any{"auth_mode": "chatgpt", "tokens": map[string]string{"id_token": "e30." + base64.RawURLEncoding.EncodeToString(claim) + ".sig", "account_id": account, "refresh_token": refresh}})
		write("auth.json", string(raw))
	}
	write("config.toml", `model="fixture"`)
	auth("ws1", "user", "refresh1")
	id, m, ok := nativeCodexRoute(home)
	if !ok || m != "fixture" {
		t.Fatal("subscription default not honored")
	}
	auth("ws1", "user", "refresh2")
	if i, o := nativeCodexIdentity(home); !o || i != id {
		t.Fatal("routine refresh invalidated approved route")
	}
	auth("ws1", "other", "refresh2")
	if i, _ := nativeCodexIdentity(home); i == id {
		t.Fatal("different subscriber accepted")
	}
	write("config.toml", `[model_providers.openai]
base_url="https://another.example"`)
	if _, ok := nativeCodexIdentity(home); ok {
		t.Fatal("overridden built-in account route accepted")
	}
	write("config.toml", `chatgpt_base_url="https://another.example"`)
	if _, ok := nativeCodexIdentity(home); ok {
		t.Fatal("redirected subscriber accepted")
	}
}

func TestNativeCodexUntrustedSourceOnlySentForSample(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell JSON-RPC fixture")
	}
	for _, scenario := range []string{"text", "tool-attempt", "changed-account"} {
		t.Run(scenario, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("CODEX_HOME", home)
			for _, key := range []string{"OPENAI_BASE_URL", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_AUTHAPI_BASE_URL", "CODEX_CHATGPT_BASE_URL", "CODEX_HOME_PROFILE", "CODEX_ACCESS_TOKEN"} {
				t.Setenv(key, "")
			}
			if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"auth_mode":"chatgpt","tokens":{"id_token":"e30.eyJodHRwczovL2FwaS5vcGVuYWkuY29tL2F1dGgiOnsiY2hhdGdwdF9hY2NvdW50X2lkIjoib3JnIiwiY2hhdGdwdF91c2VyX2lkIjoidSJ9fQ.x","account_id":"org"}}`), 0600); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			bin := filepath.Join(dir, "codex-fixture")
			answer := `"text":"[]"`
			if scenario == "tool-attempt" {
				answer = `"text":null`
			}
			script := `#!/bin/sh
test -L "$CODEX_HOME/auth.json" && test -L "$CODEX_HOME/auth.lock" || exit 9
while IFS= read -r m; do
case "$m" in
*'"method":"initialize"'*) echo '{"id":1,"result":{}}';;
*'"method":"initialized"'*) ;;
*'"method":"thread/start"'*) echo '{"id":2,"result":{"thread":{"id":"private-root"}}}';;
*'"method":"thread/shellCommand"'*) case "$m" in *'"command":"echo ready"'*) ;; *) exit 3;; esac
 echo '{"method":"item/completed","params":{"item":{"type":"commandExecution","status":"completed","source":"userShell","exitCode":0,"aggregatedOutput":"ready"}}}'
 echo '{"method":"turn/completed","params":{"turn":{"id":"seed","status":"completed"}}}'
 echo '{"id":3,"result":{}}';;
*'"method":"account/read"'*) echo '{"id":4,"result":{"account":{"type":"chatgpt"},"userId":"u","workspaceRouting":{"chatgptAccountId":"org"}}}';;
*'"method":"thread/inject_items"'*) case "$m" in *private-source*) ;; *) exit 4;; esac
 echo '{"id":5,"result":{}}';;
*'"method":"thread/sample"'*) case "$m" in *private-source*) exit 5;; esac
 echo '{"id":6,"result":{"sourceTurnId":"seed",` + answer + `}}'; exit 0;;
*) exit 1;;
esac
done
`
			if scenario == "changed-account" {
				script = strings.Replace(script, `"userId":"u"`, `"userId":"other"`, 1)
				script = strings.Replace(script, `*'"method":"thread/inject_items"'*)`, `*'"method":"thread/inject_items"'*) touch leaked;`, 1)
			}
			if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			expected, ok := nativeCodexIdentity(home)
			if !ok {
				t.Fatal("missing subscription")
			}
			text, err := runNativeCodexPinned(ctx, bin, "default", strings.Repeat("private-source", 500), dir, expected)
			if _, leakErr := os.Stat(filepath.Join(dir, "leaked")); !os.IsNotExist(leakErr) {
				t.Fatal("source reached a different subscriber")
			}
			if scenario != "text" && err == nil || scenario == "text" && (err != nil || text != "[]") {
				t.Fatalf("text=%q err=%v", text, err)
			}
			if match, _ := filepath.Glob(filepath.Join(dir, "codex-sample-*")); len(match) != 0 {
				t.Fatal("temporary history retained")
			}
		})
	}
}
