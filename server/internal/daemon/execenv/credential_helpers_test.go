package execenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// by AI.Coding

func TestWriteCredentialHelpersEmpty(t *testing.T) {
	set, err := WriteCredentialHelpers(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("empty creds: %v", err)
	}
	if set != nil {
		t.Fatalf("empty creds should return nil set, got %+v", set)
	}
}

func TestWriteCredentialHelpersGitAskpass(t *testing.T) {
	dir := t.TempDir()
	set, err := WriteCredentialHelpers(dir, map[string]string{
		"GITLAB_TOKEN": "glpat-abcdef1234",
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	defer set.Cleanup()

	script, ok := set.Env["GIT_ASKPASS"]
	if !ok {
		t.Fatalf("GIT_ASKPASS not set; env=%v", set.Env)
	}
	if !strings.HasPrefix(script, dir) {
		t.Fatalf("helper outside task temp dir: %s", script)
	}

	info, err := os.Stat(script)
	if err != nil {
		t.Fatalf("stat helper: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("helper perms = %v, want 0700", info.Mode().Perm())
	}
	if got := info.Mode().Perm(); got&0o077 != 0 {
		t.Fatalf("helper is group/other accessible: %v", got)
	}
}

func TestWriteCredentialHelpersSecretNotInEnv(t *testing.T) {
	dir := t.TempDir()
	set, err := WriteCredentialHelpers(dir, map[string]string{
		"GITLAB_TOKEN": "glpat-secret-value",
		"MY_TOKEN":     "plain-value",
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	defer set.Cleanup()
	// The GitLab token never lands in the environment; the general variable
	// does (that is how the agent consumes it).
	if _, leaked := set.Env["GITLAB_TOKEN"]; leaked {
		t.Fatal("GITLAB_TOKEN leaked into the agent environment")
	}
	if set.Env["MY_TOKEN"] != "plain-value" {
		t.Fatalf("MY_TOKEN = %q, want the plain value", set.Env["MY_TOKEN"])
	}
	for _, v := range set.Env {
		if strings.Contains(v, "glpat-secret-value") {
			t.Fatalf("gitlab secret appeared in env value %q", v)
		}
	}
}

func TestWriteCredentialHelperExecutes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell helper execution test is unix-only")
	}
	set, err := WriteCredentialHelpers(t.TempDir(), map[string]string{
		"GITLAB_TOKEN": "glpat-exec-ok",
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	defer set.Cleanup()

	script := set.Env["GIT_ASKPASS"]
	out, err := exec.Command(script, "Password:").Output()
	if err != nil {
		t.Fatalf("execute helper: %v", err)
	}
	if strings.TrimSpace(string(out)) != "glpat-exec-ok" {
		t.Fatalf("helper output = %q", string(out))
	}
}

func TestWriteCredentialHelperQuotesInSecret(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell helper execution test is unix-only")
	}
	set, err := WriteCredentialHelpers(t.TempDir(), map[string]string{
		"GITLAB_TOKEN": "pass'word\"with'quotes",
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	defer set.Cleanup()

	out, err := exec.Command(set.Env["GIT_ASKPASS"], "prompt").Output()
	if err != nil {
		t.Fatalf("execute helper with quoted secret: %v", err)
	}
	if strings.TrimSpace(string(out)) != "pass'word\"with'quotes" {
		t.Fatalf("helper output = %q", string(out))
	}
}

func TestWriteCredentialHelpersGeneralVariablePlainEnv(t *testing.T) {
	dir := t.TempDir()
	set, err := WriteCredentialHelpers(dir, map[string]string{
		"MY_SERVICE_PASSWORD": "pw-123",
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	defer set.Cleanup()
	if set.Env["MY_SERVICE_PASSWORD"] != "pw-123" {
		t.Fatalf("env = %v, want the variable as a plain environment entry", set.Env)
	}
	if _, askpass := set.Env["GIT_ASKPASS"]; askpass {
		t.Fatal("a non-GitLab variable must not create a git askpass helper")
	}
}

func TestCredentialHelperCleanupRemovesFiles(t *testing.T) {
	dir := t.TempDir()
	set, err := WriteCredentialHelpers(dir, map[string]string{
		"GITLAB_TOKEN": "tok",
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	script := set.Env["GIT_ASKPASS"]
	if err := set.Cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if _, err := os.Stat(script); !os.IsNotExist(err) {
		t.Fatalf("helper still present after cleanup: %v", err)
	}
	// Idempotent second call.
	if err := set.Cleanup(); err != nil {
		t.Fatalf("second cleanup: %v", err)
	}
}

func TestWriteCredentialHelpersHelperUnderTaskDir(t *testing.T) {
	base := t.TempDir()
	set, err := WriteCredentialHelpers(filepath.Join(base, "task-1"), map[string]string{
		"GITLAB_TOKEN": "tok",
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	defer set.Cleanup()
	if set.Dir != filepath.Join(base, "task-1", "creds") {
		t.Fatalf("helpers dir = %s", set.Dir)
	}
}
