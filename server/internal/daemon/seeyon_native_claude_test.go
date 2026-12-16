package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNativeClaudeUsesIsolatedSignedInTurn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	for _, scenario := range []string{"signed-in", "static-api", "logged-out", "changed-org", "changed-user", "managed-hook", "quota"} {
		t.Run(scenario, func(t *testing.T) {
			d := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", d)
			for _, v := range os.Environ() {
				k, _, _ := strings.Cut(v, "=")
				if claudeNativeRouteSetting(k) {
					t.Setenv(k, "")
				}
			}
			if err := os.WriteFile(filepath.Join(d, ".claude.json"), []byte(`{"oauthAccount":{"accountUuid":"member","organizationUuid":"org","emailAddress":"a@example.invalid"}}`), 0600); err != nil {
				t.Fatal(err)
			}
			if scenario == "static-api" {
				t.Setenv("ANTHROPIC_API_KEY", "fixture-key")
			}
			digest, ok := nativeClaudeIdentity()
			if !ok {
				t.Fatal("fixture has no identity")
			}
			t.Setenv("TEST_SCENARIO", scenario)
			bin := filepath.Join(d, "fixture")
			script := `#!/bin/sh
if [ "$1" = "auth" ]; then
 touch auth-checked
 case "$TEST_SCENARIO" in
 logged-out) echo '{"loggedIn":false}';;
 changed-org) echo '{"loggedIn":true,"authMethod":"claude.ai","orgId":"other","email":"a@example.invalid"}';;
 *) echo '{"loggedIn":true,"authMethod":"claude.ai","orgId":"org","email":"a@example.invalid"}';;
 esac
 exit 0
fi
test "$1" = --print && test "$2" = --safe-mode && test "$3" = --tools && test "$4" = "" && test "$5" = --strict-mcp-config || exit 21
case " $* " in *"--disable-slash-commands --no-session-persistence --setting-sources user"*) ;; *) exit 22;; esac
case " $* " in *"--model chosen"*) ;; *) exit 23;; esac
case " $* " in *private-fixture*) exit 24;; esac
while IFS= read -r line; do
 case "$line" in
 *'"request_id":"initialize"'*)
  who='a@example.invalid'; [ "$TEST_SCENARIO" != changed-user ] || who='b@example.invalid'
  printf '{"type":"control_response","response":{"request_id":"initialize","subtype":"success","response":{"account":{"email":"%s"}}}}\n' "$who";;
 *'"request_id":"get_settings"'*)
  sources='[{"source":"flagSettings","settings":{"disableAllHooks":true}}]'
  [ "$TEST_SCENARIO" != managed-hook ] || sources='[{"source":"policySettings","settings":{"hooks":{"UserPromptSubmit":[]}}}]'
  printf '{"type":"control_response","response":{"request_id":"get_settings","subtype":"success","response":{"effective":{"disableAllHooks":true},"sources":%s}}}\n' "$sources";;
 *private-fixture*)
  touch received
  if [ "$TEST_SCENARIO" = quota ]; then echo '{"type":"result","subtype":"error","is_error":true,"result":"rate_limit_exceeded"}'
  else echo '{"type":"result","subtype":"success","is_error":false,"result":"[]"}'; fi
  exit 0;;
 *) exit 29;;
 esac
done
`
			if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			out, err := runNativeClaudePinned(ctx, bin, "chosen", "private-fixture", d, digest)
			_, received := os.Stat(filepath.Join(d, "received"))
			_, checked := os.Stat(filepath.Join(d, "auth-checked"))
			if (scenario == "static-api") != (os.IsNotExist(checked)) {
				t.Fatalf("auth status checker: %v", checked)
			}
			switch scenario {
			case "signed-in", "static-api":
				if out != "[]" || err != nil || received != nil {
					t.Fatalf("output=%q err=%v", out, err)
				}
			case "quota":
				var failure *extractionProviderFailure
				if !errors.As(err, &failure) || !failure.quotaLimited() {
					t.Fatalf("lost quota: %v", err)
				}
			default:
				if err == nil || !os.IsNotExist(received) {
					t.Fatal("released source on failed preflight")
				}
			}
		})
	}
}
func TestNativeClaudeRouteTracksLoginAndModel(t *testing.T) {
	for _, env := range os.Environ() {
		key, _, _ := strings.Cut(env, "=")
		if strings.HasPrefix(key, "ANTHROPIC_") || strings.HasPrefix(key, "CLAUDE_CODE_") {
			t.Setenv(key, "")
		}
	}
	d := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", d)
	if _, ok := nativeClaudeIdentity(); ok {
		t.Fatal("missing account accepted")
	}
	identity := func(uuid, unrelated string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(d, ".claude.json"), []byte(`{"oauthAccount":{"accountUuid":"`+uuid+`","organizationUuid":"org","emailAddress":"fixture@example.invalid"},"unrelated":"`+unrelated+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		id, ok := nativeClaudeIdentity()
		if !ok || len(id) != 64 {
			t.Fatal("missing route")
		}
		return id
	}
	a := identity("user-a", "initial")
	if a != identity("user-a", strings.Repeat("x", 300<<10)) || a == identity("user-b", "changed") {
		t.Fatal("unstable or identical account routes")
	}
	b := identity("user-a", "changed")
	t.Setenv("ANTHROPIC_MODEL", "new-model")
	if changed, ok := nativeClaudeIdentity(); !ok || b == changed {
		t.Fatal("model change did not invalidate route")
	}
}
