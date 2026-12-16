package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/taskidentity"
)

// The helper models the provider process. The real CLI runs below it with all
// MULTICA variables removed, a different cwd, and an unrelated personal profile.
type identityIntegrationInput struct {
	Binary   string
	Home     string
	Cwd      string
	Result   string
	Mode     string
	Identity taskidentity.Identity
	Args     []string
}
type identityIntegrationResult struct {
	Code   int
	Output string
}

func identityIntegrationEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "MULTICA_") || key == "HOME" || key == "USERPROFILE" || key == "XDG_CONFIG_HOME" || key == "CODEX_TASK_IDENTITY_HELPER" {
			continue
		}
		env = append(env, entry)
	}
	return env
}

func TestSeeyonTaskIdentityIntegrationHelper(t *testing.T) {
	if os.Getenv("CODEX_TASK_IDENTITY_HELPER") != "1" {
		return
	}
	var input identityIntegrationInput
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		t.Fatal(err)
	}
	if input.Mode != "human" {
		registration, err := taskidentity.Register(input.Identity)
		if err != nil {
			t.Fatal(err)
		}
		root, err := taskidentity.RegistryRoot()
		if err != nil {
			t.Fatal(err)
		}
		// Remove only this helper's metadata, after its child and Close complete.
		defer func() { _ = os.Remove(filepath.Join(root, strconv.Itoa(os.Getpid())+".json")) }()
		// Defers run in reverse order: revoke before removing metadata.
		defer func() {
			if err := registration.Close(); err != nil {
				t.Error(err)
			}
		}()
		if input.Mode == "revoked" {
			if err := registration.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if input.Mode == "missing" {
			paths, err := filepath.Glob(filepath.Join(input.Identity.ConfigRoot, "task-identity", "*.json"))
			if err != nil || len(paths) != 1 {
				t.Fatalf("credential files = %d: %v", len(paths), err)
			}
			if err := os.Remove(paths[0]); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, input.Binary, append([]string{"--test-task-identity-cli"}, input.Args...)...)
	cmd.Dir = input.Cwd
	cmd.Env = append(identityIntegrationEnv(), "HOME="+input.Home, "USERPROFILE="+input.Home, "XDG_CONFIG_HOME="+input.Home)
	output, err := cmd.CombinedOutput()
	result := identityIntegrationResult{Output: string(output)}
	if err != nil {
		var exit *exec.ExitError
		if e, ok := err.(*exec.ExitError); ok {
			exit = e
		}
		if exit == nil {
			t.Fatalf("start CLI: %v", err)
		}
		result.Code = exit.ExitCode()
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input.Result, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSeeyonTaskIdentityCLIIntegration(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	type request struct{ Token, Agent, Task, Workspace, Method string }
	var mu sync.Mutex
	var requests []request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, request{r.Header.Get("Authorization"), r.Header.Get("X-Agent-ID"), r.Header.Get("X-Task-ID"), r.Header.Get("X-Workspace-ID"), r.Method})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"comment","name":"Test user","email":"test@example.invalid"}`)
	}))
	defer server.Close()
	run := func(t *testing.T, name, mode string, flags ...string) identityIntegrationResult {
		t.Helper()
		dir := t.TempDir()
		home, cwd := filepath.Join(dir, "home"), filepath.Join(dir, "unrelated-cwd")
		if err := os.MkdirAll(filepath.Join(home, ".multica"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(cwd, 0700); err != nil {
			t.Fatal(err)
		}
		config, _ := json.Marshal(map[string]string{"server_url": server.URL, "token": "mul_dummy_personal", "workspace_id": "personal-workspace"})
		if err := os.WriteFile(filepath.Join(home, ".multica", "config.json"), config, 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{"issue", "comment", "add", "12345678-1234-1234-1234-123456789abc", "--content", "identity regression"}
		args = append(args, flags...)
		input := identityIntegrationInput{Binary: binary, Home: home, Cwd: cwd, Result: filepath.Join(dir, "result.json"), Mode: mode,
			Identity: taskidentity.Identity{Token: "mat_" + name, ServerURL: server.URL, WorkspaceID: "workspace-" + name, AgentID: "agent-" + name, TaskID: "task-" + name, ConfigRoot: filepath.Join(dir, "task-config")}, Args: args}
		data, _ := json.Marshal(input)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		helper := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSeeyonTaskIdentityIntegrationHelper$")
		helper.Env = append(identityIntegrationEnv(), "CODEX_TASK_IDENTITY_HELPER=1", "HOME="+home, "USERPROFILE="+home)
		helper.Stdin = strings.NewReader(string(data))
		if output, err := helper.CombinedOutput(); err != nil {
			t.Fatalf("provider helper: %v\n%s", err, output)
		}
		resultData, err := os.ReadFile(input.Result)
		if err != nil {
			t.Fatal(err)
		}
		var result identityIntegrationResult
		if err := json.Unmarshal(resultData, &result); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(result.Output, input.Identity.Token) {
			t.Fatal("CLI output leaked task credential")
		}
		return result
	}
	// Sibling providers must restore their own identity even when executing at once.
	t.Run("concurrent tasks", func(t *testing.T) {
		var wg sync.WaitGroup
		for _, name := range []string{"alpha", "beta"} {
			wg.Add(1)
			go func(name string) {
				defer wg.Done()
				if result := run(t, name, "active"); result.Code != 0 {
					t.Errorf("%s CLI exit %d: %s", name, result.Code, result.Output)
				}
			}(name)
		}
		wg.Wait()
		mu.Lock()
		defer mu.Unlock()
		if len(requests) != 2 {
			t.Fatalf("requests = %d", len(requests))
		}
		seen := map[string]bool{}
		for _, r := range requests {
			name := strings.TrimPrefix(r.Token, "Bearer mat_")
			if (name != "alpha" && name != "beta") || r.Agent != "agent-"+name || r.Task != "task-"+name || r.Workspace != "workspace-"+name || r.Method != http.MethodPost {
				t.Fatalf("wrong task attribution: %+v", r)
			}
			seen[name] = true
		}
		if len(seen) != 2 {
			t.Fatal("concurrent providers shared one identity")
		}
	})
	for _, mode := range []string{"revoked", "missing", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			mu.Lock()
			before := len(requests)
			mu.Unlock()
			var flags []string
			if mode == "conflict" {
				flags = []string{"--workspace-id", "foreign-workspace"}
			}
			result := run(t, mode, mode, flags...)
			if result.Code == 0 || !strings.Contains(result.Output, "Stop and report") {
				t.Fatalf("expected actionable nonzero exit: %+v", result)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(requests) != before {
				t.Fatal("rejected identity reached HTTP server")
			}
		})
	}
	t.Run("human profile remains usable", func(t *testing.T) {
		result := run(t, "human", "human")
		if result.Code != 0 {
			t.Fatalf("human CLI exit %d: %s", result.Code, result.Output)
		}
		mu.Lock()
		defer mu.Unlock()
		r := requests[len(requests)-1]
		if r.Token != "Bearer mul_dummy_personal" || r.Agent != "" || r.Task != "" || r.Workspace != "personal-workspace" {
			t.Fatalf("human attribution: %+v", r)
		}
	})
}
