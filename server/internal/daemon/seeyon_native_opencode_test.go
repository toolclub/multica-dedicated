package daemon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func isolateNativeOpenCode(t *testing.T) {
	t.Helper()
	for _, k := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(k, t.TempDir())
	}
	for _, k := range []string{"MULTICA_OPENCODE_MEMORY_BASE_URL", "OPENCODE_CONFIG", "OPENCODE_CONFIG_CONTENT", "OPENCODE_CONFIG_DIR", "OPENCODE_AUTH_CONTENT", "OPENCODE_CONSOLE_TOKEN", "OPENCODE_TEST_MANAGED_CONFIG_DIR", "OPENCODE_DB", "OPENCODE_MODELS_URL", "OPENCODE_MODELS_PATH"} {
		t.Setenv(k, "")
	}
}

func TestNativeOpenCodeAuthRotationAndIsolatedRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test executable")
	}
	isolateNativeOpenCode(t)
	data := filepath.Join(os.Getenv("XDG_DATA_HOME"), "opencode")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(data, "auth.json")
	identity := func(key string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(`{"demo":{"type":"api","key":"`+key+`"}}`), 0600); err != nil {
			t.Fatal(err)
		}
		id, ok := nativeOpenCodeIdentity()
		if !ok || len(id) != 64 || strings.Contains(id, key) {
			t.Fatal("expected opaque native route")
		}
		return id
	}
	old := identity("fixture-one")
	current := identity("fixture-two")
	if current == old {
		t.Fatal("stale account route")
	}
	bin := filepath.Join(t.TempDir(), "fake-opencode")
	script := `#!/bin/sh
[ "$*" = 'run --pure --format json --title Multica extraction --model demo/sample' ] || exit 7
[ "$(cat)" = 'sample-private-source' ] || exit 8
[ "$OPENCODE_DB" = ':memory:' ] && [ "$OPENCODE_PERMISSION" = '{"*":"deny"}' ] || exit 9
[ "$OPENCODE_AUTH_CONTENT" = '{"demo":{"type":"api","key":"fixture-two"}}' ] || exit 10
[ "$(cd "$XDG_DATA_HOME/.." && pwd -P)" = "$(pwd -P)" ] || exit 11
printf '%s\n' '{"type":"text","part":{"text":"[1]"}}' '{"type":"step_finish","part":{"reason":"stop"}}'
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := runNativeOpenCodePinned(context.Background(), bin, "demo/sample", "sample-private-source", dir, old); err == nil {
		t.Fatal("rotated account received an earlier job")
	}
	answer, err := runNativeOpenCodePinned(context.Background(), bin, "demo/sample", "sample-private-source", dir, current)
	if err != nil || answer != "[1]" {
		t.Fatalf("run failed: %q, %v", answer, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("extraction state retained")
	}
}

func TestNativeOpenCodeRejectsToolOrPartialReply(t *testing.T) {
	text := `{"type":"text","part":{"text":"[1]"}}`
	for _, tail := range []string{"", `{"type":"step_finish","part":{"reason":"length"}}`, `{"type":"tool_use"}`, `{"type":"error"}`, `{"type":"step_finish","part":{"reason":"stop"}}{"type":"tool_use"}`} {
		if _, err := nativeOpenCodeAnswer([]byte(text + "\n" + tail)); err == nil {
			t.Fatal("accepted incomplete or privileged reply")
		}
	}
}

func TestOpenCodeNativeReadsOrganizationStateWithoutSQLiteCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PATH fixture")
	}
	isolateNativeOpenCode(t)
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python sqlite3 fixture")
	}
	if err = exec.Command(py, "-I", "-c", "import sqlite3").Run(); err != nil {
		t.Skip("sqlite3 unavailable")
	}
	bin := t.TempDir()
	if err = os.Symlink(py, filepath.Join(bin, "python3")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	db := filepath.Join(t.TempDir(), "account.db")
	t.Setenv("OPENCODE_DB", db)
	write := func(sql string) {
		t.Helper()
		cmd := exec.Command(py, "-I", "-c", "import sqlite3, sys; c=sqlite3.connect(sys.argv[1]); c.execute(sys.argv[2]); c.commit()", db, sql)
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	write("CREATE TABLE account_state(id INTEGER PRIMARY KEY,active_account_id TEXT, active_org_id TEXT)")
	if !openCodeLocalAccount(true) {
		t.Fatal("empty account state declined")
	}
	write("INSERT INTO account_state VALUES(1,'sample','active')")
	if openCodeLocalAccount(true) {
		t.Fatal("remote organization ignored")
	}
}

func TestNativeOpenCodeDoesNotCopyLocalToolsOrRemoteAccountPolicy(t *testing.T) {
	isolateNativeOpenCode(t)
	configDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	writePiExtractionConfig(t, configDir, "opencode.json", map[string]any{
		"model": "demo/m", "mcp": map[string]any{"secret": map[string]any{"type": "local", "command": []string{"fixture"}}},
		"permission": "allow", "share": "auto", "instructions": []string{"other_workspace.md"},
	})
	cfg, _, _, ok := nativeOpenCodeSettings()
	if !ok || cfg["permission"] != "deny" || cfg["share"] != "disabled" || cfg["mcp"] != nil || cfg["instructions"] != nil {
		t.Fatalf("unsafe settings projection")
	}
	authDir := filepath.Join(os.Getenv("XDG_DATA_HOME"), "opencode")
	if err := os.MkdirAll(authDir, 0700); err != nil {
		t.Fatal(err)
	}
	writePiExtractionConfig(t, authDir, "auth.json", map[string]any{"remote": map[string]string{"type": "wellknown"}})
	if _, ok := nativeOpenCodeIdentity(); ok {
		t.Fatal("external policy source was accepted")
	}
}

func TestNativeOpenCodePinRejectsChangedGatewayOrRecentModelBeforeLaunching(t *testing.T) {
	isolateNativeOpenCode(t)
	t.Setenv("DEMO_MODEL_API_KEY", "fixture-one")
	recentDir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "opencode")
	if err := os.MkdirAll(recentDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeRecent := func(name string) {
		writePiExtractionConfig(t, recentDir, "model.json", map[string]any{"recent": []map[string]string{{"providerID": "demo", "modelID": name}}})
	}
	writeRecent("first")
	pin, ok := nativeOpenCodeIdentity()
	if !ok {
		t.Fatal("missing initial pin")
	}
	for _, change := range []string{"recent", "env", "catalog"} {
		if change == "recent" {
			writeRecent("second")
		} else if change == "env" {
			writeRecent("first")
			t.Setenv("DEMO_MODEL_API_KEY", "fixture-two")
		} else {
			t.Setenv("DEMO_MODEL_API_KEY", "fixture-one")
			dir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "opencode")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			writePiExtractionConfig(t, dir, "models.json", map[string]any{"second": map[string]string{"id": "other"}})
		}
		if _, err := runNativeOpenCodePinned(context.Background(), filepath.Join(t.TempDir(), "never-run"), "default", "private", t.TempDir(), pin); err != errExtractionModel {
			t.Fatalf("%s did not reject changed private route", change)
		}
	}
}

func TestNativeOpenCodeCloudAccountScope(t *testing.T) {
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/path/to/changing-account")
	config := map[string]any{"model": json.RawMessage(`"enterprise/glm"`), "provider": json.RawMessage(`{"cloud":{"npm":"@ai-sdk/google-vertex"}}`)}
	if openCodeExternalAccount("default", config) {
		t.Fatal("unrelated cloud credentials blocked explicit company route")
	}
	if !openCodeExternalAccount("cloud/gemini", config) || !openCodeExternalAccount("default", map[string]any{}) {
		t.Fatal("accepted a mutable external account")
	}
}
