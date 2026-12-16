package daemon

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func agentAppRoutingDaemon(t *testing.T) *Daemon {
	t.Helper()
	// Path repair has separate tests. This fixture exercises connector selection
	// using test-created executables without invoking any installed client.
	originalLaunchPath := executablePathForLaunch
	executablePathForLaunch = func(string) (string, bool, error) { return "", false, nil }
	t.Cleanup(func() { executablePathForLaunch = originalLaunchPath })
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	dir := t.TempDir()
	helper := filepath.Join(dir, "claude-helper"+suffix)
	model := filepath.Join(dir, "model-wrapper"+suffix)
	for _, path := range []string{helper, model} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 99\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return &Daemon{cfg: Config{WorkspacesRoot: t.TempDir(), Agents: map[string]AgentEntry{"claude": {Path: helper}, "pi": {Path: model}, "codex": {Path: model}}}, logger: slog.New(slog.NewTextHandler(io.Discard, nil)), runtimeIndex: map[string]Runtime{
		"20000000-0000-4000-8000-000000000001": {ID: "20000000-0000-4000-8000-000000000001", Provider: "pi"},
	}}
}

func TestManagedAgentAppUsesAuthorizerEntryInsteadOfCustomModel(t *testing.T) {
	d := agentAppRoutingDaemon(t)
	execution := &Runtime{ID: "20000000-0000-4000-8000-000000000001", Provider: "pi", ProfileID: "custom-model-profile"}
	d.recordProfileLaunch(execution.ProfileID, d.cfg.Agents["pi"].Path, "1.0.0", []string{"--model-custom-args"})
	path, err := d.resolveSeeyonAuthorizer(context.Background(), execution, "claude", false)
	if err != nil || path != d.cfg.Agents["claude"].Path || path == d.cfg.Agents["pi"].Path {
		t.Fatalf("native helper used model launch instead of independent connector: %v", err)
	}
	execution.Provider = "codex"
	if _, err = d.resolveSeeyonAuthorizer(context.Background(), execution, "codex", true); err == nil {
		t.Fatal("custom model was admitted to legacy direct Codex credentials")
	}
	if _, err = d.resolveSeeyonAuthorizer(context.Background(), execution, "claude", false); err != nil {
		t.Fatal("managed connector unnecessarily rejected custom executor")
	}
	if _, err = d.resolveSeeyonAuthorizer(context.Background(), execution, "pi", false); err == nil {
		t.Fatal("native Pi DCR was selected as a managed authorizer")
	}
	delete(d.cfg.Agents, "claude")
	if _, err = d.resolveSeeyonAuthorizer(context.Background(), execution, "claude", false); err == nil || err.Error() != "authorizer_unavailable" {
		t.Fatal("missing connector silently fell back to model executable")
	}
}

func TestAgentAppAuthorizerSelectionFallsBackInOrder(t *testing.T) {
	d := agentAppRoutingDaemon(t)
	execution := &Runtime{Provider: "pi"}
	d.cfg.Agents["opencode"] = d.cfg.Agents["claude"]
	original := probeAgentCLIs
	probeAgentCLIs = func() map[string]AgentEntry { return nil }
	t.Cleanup(func() { probeAgentCLIs = original })
	candidates := []string{"claude", "opencode", protocol.AgentAppManagedCodex}
	for i, expected := range candidates {
		result := d.selectSeeyonAuthorizer(context.Background(), execution, candidates)
		if result.Status != "available" || result.AuthorizationProvider != expected {
			t.Fatalf("selection %d: expected %s, got %+v", i, expected, result)
		}
		if expected == protocol.AgentAppManagedCodex {
			expected = "codex"
		}
		delete(d.cfg.Agents, expected)
	}
	if result := d.selectSeeyonAuthorizer(context.Background(), execution, candidates); result.ErrorCode != "authorizer_install_required" {
		t.Fatalf("all CLIs missing: %+v", result)
	}
}

func TestAgentAppExecutionFencePrecedesConnectorResolution(t *testing.T) {
	base := protocol.AgentAppTaskBinding{PluginID: "figma", AgentID: "10000000-0000-4000-8000-000000000001", RuntimeID: "20000000-0000-4000-8000-000000000001", Provider: "pi", AuthorizationProvider: "claude", AuthorizationRuntimeID: "20000000-0000-4000-8000-000000000002"}
	for name, mutate := range map[string]func(*protocol.AgentAppTaskBinding){
		"other Agent":           func(b *protocol.AgentAppTaskBinding) { b.AgentID = "10000000-0000-4000-8000-000000000002" },
		"old execution runtime": func(b *protocol.AgentAppTaskBinding) { b.RuntimeID = b.AuthorizationRuntimeID },
		"other executor":        func(b *protocol.AgentAppTaskBinding) { b.Provider = "claude" },
	} {
		t.Run(name, func(t *testing.T) {
			d := agentAppRoutingDaemon(t)
			binding := base
			mutate(&binding)
			task := Task{ID: "40000000-0000-4000-8000-000000000001", AgentID: base.AgentID, RuntimeID: base.RuntimeID, AgentAppBindings: []protocol.AgentAppTaskBinding{binding}}
			_, bridges, release, err := d.acquireSeeyonAgentApps(context.Background(), context.Background(), &task, "pi", "", "/must-not-use-model")
			release()
			if err == nil || !strings.Contains(err.Error(), "runtime binding changed") || len(bridges) != 0 || d.agentApps != nil {
				t.Fatal("execution fence did not stop connector acquisition first")
			}
		})
	}
}

func TestAgentAppRejectsDuplicateBindingBeforeTakingNativeLock(t *testing.T) {
	d := agentAppRoutingDaemon(t)
	provider := "pi"
	binding := protocol.AgentAppTaskBinding{PluginID: "figma", AgentID: "10000000-0000-4000-8000-000000000001", RuntimeID: "20000000-0000-4000-8000-000000000001", Provider: provider, AuthorizationProvider: "claude"}
	task := Task{AgentID: binding.AgentID, RuntimeID: binding.RuntimeID, AgentAppBindings: []protocol.AgentAppTaskBinding{binding, binding}}
	_, _, release, err := d.acquireSeeyonAgentApps(context.Background(), context.Background(), &task, provider, "", "/must-not-use-model")
	release()
	if err == nil || err.Error() != "duplicate application binding" || d.agentApps != nil {
		t.Fatal("duplicate binding reached a native account lock")
	}
}

func TestAgentAppMissingAuthorizerDoesNotBlockTask(t *testing.T) {
	d := agentAppRoutingDaemon(t)
	delete(d.cfg.Agents, "claude")
	binding := protocol.AgentAppTaskBinding{PluginID: "figma", AgentID: "10000000-0000-4000-8000-000000000001", RuntimeID: "20000000-0000-4000-8000-000000000001", Provider: "pi", AuthorizationProvider: "claude", AuthorizationRuntimeID: "20000000-0000-4000-8000-000000000002"}
	task := Task{AgentID: binding.AgentID, RuntimeID: binding.RuntimeID, AgentAppBindings: []protocol.AgentAppTaskBinding{binding}}
	mcp, bridges, release, err := d.acquireSeeyonAgentApps(context.Background(), context.Background(), &task, "pi", t.TempDir(), "/must-not-use-model")
	defer release()
	if err != nil || len(mcp) != 0 || len(bridges) != 0 || len(task.AgentAppBindings) != 0 {
		t.Fatalf("optional app blocked task or retained privileges: %v", err)
	}
	if len(task.AgentAppWarnings) != 1 || task.AgentAppWarnings[0].Code != "authorizer_unavailable" {
		t.Fatalf("missing warning: %+v", task.AgentAppWarnings)
	}
}
