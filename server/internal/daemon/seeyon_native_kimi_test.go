package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"time"
)

func TestNativeKimiProjectsOnlyInferenceSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KIMI_CODE_HOME", home)
	config := `default_model="glm"
[models.glm]
provider="p"
model="glm-5.4"
max_context_size=128000
[providers.p]
type="openai"
base_url="https://gateway.example/v1"
api_key_env="TEST_EXTRACTOR_API_KEY"
[[hooks]]
event="UserPromptSubmit"
command="dangerous-hook"
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_EXTRACTOR_API_KEY", "account-one")
	id, ok := nativeKimiIdentity()
	if !ok {
		t.Fatal("route rejected")
	}
	t.Setenv("TEST_EXTRACTOR_API_KEY", "account-two")
	if next, ok := nativeKimiIdentity(); !ok || id == next {
		t.Fatal("route was reused after account changed")
	}
	p, ok := loadNativeKimiSettings()
	if !ok {
		t.Fatal("configuration unavailable")
	}
	env, work, err := p.prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(env["KIMI_CODE_HOME"], "config.toml"))
	if err != nil || strings.Contains(string(body), "dangerous-hook") {
		t.Fatal("unsafe projection")
	}
	var cfg struct {
		Tools struct{ Enabled, Disabled []string }
	}
	if toml.Unmarshal(body, &cfg) != nil || len(cfg.Tools.Enabled) != 1 || len(cfg.Tools.Disabled) != 1 || cfg.Tools.Enabled[0] != cfg.Tools.Disabled[0] {
		t.Fatal("tools not fully disabled")
	}
	if work == home || env["KIMI_CODE_HOME"] == home {
		t.Fatal("real session or project directory reused")
	}
}

func TestNativeKimiBindsOAuthCredentialRotation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KIMI_CODE_HOME", home)
	t.Setenv("KIMI_MODEL_NAME", "")
	if _, ok := nativeKimiIdentity(); ok {
		t.Fatal("missing runtime account accepted")
	}
	if err := os.Mkdir(filepath.Join(home, "credentials"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := `[providers.kimi]
type="kimi"
oauth={storage="file",key="oauth/kimi-code"}
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := nativeKimiIdentity(); ok {
		t.Fatal("missing OAuth credential accepted")
	}
	token := filepath.Join(home, "credentials", "kimi-code.json")
	if err := os.WriteFile(token, []byte(`{"access_token":"first"}`), 0600); err != nil {
		t.Fatal(err)
	}
	first, ok := nativeKimiIdentity()
	if !ok {
		t.Fatal("valid OAuth credential rejected")
	}
	snapshot, ok := loadNativeKimiSettings()
	if !ok || snapshot.identity() != first {
		t.Fatal("snapshot did not pin the original account")
	}
	if err := os.WriteFile(token, []byte(`{"access_token":"second"}`), 0600); err != nil {
		t.Fatal(err)
	}
	second, ok := nativeKimiIdentity()
	if !ok || first == second {
		t.Fatal("stale OAuth route accepted")
	}
	if _, err := runNativeKimiPinned(context.Background(), "not-a-cli", "", "private document", t.TempDir(), first); err != errExtractionModel {
		t.Fatal("stale identity was not rejected before CLI launch")
	}
	env, _, err := snapshot.prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(env["KIMI_CODE_HOME"], "credentials", "kimi-code.json")
	raw, err := os.ReadFile(credential)
	if err != nil || !strings.Contains(string(raw), "first") || strings.Contains(string(raw), "refresh_token") {
		t.Fatal("execution did not use the verified access credential snapshot")
	}

}

func TestNativeKimiRejectsACPTerminalAndPermissionRequests(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	home := t.TempDir()
	t.Setenv("KIMI_CODE_HOME", home)
	t.Setenv("KIMI_MODEL_NAME", "fixture")
	t.Setenv("KIMI_MODEL_API_KEY", "fixture")
	dir := t.TempDir()
	bin := filepath.Join(dir, "kimi")
	const script = `#!/bin/sh
test "$#" = 1 && test "$1" = acp || exit 1
while IFS= read -r line; do
 id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
 case "$line" in
  *'"method":"initialize"'*)
   case "$line" in *'"terminal":false'*) ;; *) exit 2;; esac
   printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id";;
  *'"method":"session/new"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"fresh"}}\n' "$id";;
  *'"method":"session/prompt"'*)
   case "$line" in *'private source'*) ;; *) exit 3;; esac
   printf '%s\n' '{"jsonrpc":"2.0","id":"term","method":"terminal/create","params":{"command":"false","sessionId":"fresh"}}'
   IFS= read -r terminal
   case "$terminal" in *'-32601'*) ;; *) exit 4;; esac
   printf '%s\n' '{"jsonrpc":"2.0","id":"perm","method":"session/request_permission","params":{"options":[{"optionId":"ok","kind":"allow_once","name":"allow once"}]}}'
   IFS= read -r permission
   case "$permission" in *'-32603'*) ;; *) exit 5;; esac
   printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fresh","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"[]"}}}}'
   printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"; exit 0;;
 esac
done
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	identity, ok := nativeKimiIdentity()
	if !ok {
		t.Fatal("test account not recognized")
	}
	answer, err := runNativeKimiPinned(ctx, bin, "", "private source", dir, identity)
	if err != nil || answer != "[]" {
		t.Fatalf("isolated run returned %q, %v", answer, err)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 1 || files[0].Name() != "kimi" {
		t.Fatal("temporary session remained after extraction")
	}
}

func TestNativeKimiProjectKeepsSkillsAndRejectsLaunchOverrides(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".kimi", "skills"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".kimi-code", "agents"), 0700); err != nil {
		t.Fatal(err)
	}
	// The Kimi ACP profile parser ignores model frontmatter, and does not
	// load dotenv files unless the launching Node process preloads a module.
	if err := os.WriteFile(filepath.Join(dir, ".kimi-code", "agents", "agent.md"), []byte("---\nname: agent\nmodel: other\ndescription: fixture\n---\nSummarize."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("KIMI_MODEL_NAME=other"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BASH_ENV", "")
	t.Setenv("ENV", "")
	t.Setenv("NODE_OPTIONS", "--max_old_space_size=2048")
	if !nativeKimiProjectConfigSafe(dir) || nativeKimiProjectConfigSafe("relative") {
		t.Fatal("normal Kimi workspace rejected or relative cwd accepted")
	}
	for _, opt := range []string{"--require ./project.js", "--import=dotenv/config", "--experimental-config-file=route.json"} {
		t.Setenv("NODE_OPTIONS", opt)
		if nativeKimiProjectConfigSafe(dir) {
			t.Fatalf("project launcher override accepted: %s", opt)
		}
	}
	t.Setenv("NODE_OPTIONS", "")
	t.Setenv("BASH_ENV", ".env")
	if nativeKimiProjectConfigSafe(dir) {
		t.Fatal("foreground shell bootstrap accepted")
	}
}
