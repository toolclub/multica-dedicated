package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/promptcontext"
)

func TestInPlaceBriefIsolatedDuringOverlappingChatAndIssue(t *testing.T) {
	for _, providers := range [][2]string{{"claude", "claude"}, {"codex", "hermes"}} {
		for _, first := range []int{0, 1} {
			tasks := [2]Task{{ID: "issue", IssueID: "issue"}, {ID: "chat", ChatSessionID: "room", ChatMessage: "Status?"}}
			t.Run(strings.Join(providers[:], "-")+"-finish-"+tasks[first].ID, func(t *testing.T) {
				env := execenv.Environment{WorkDir: t.TempDir(), LocalDirectory: true}
				filename := "AGENTS.md"
				if providers[0] == "claude" {
					filename = "CLAUDE.md"
				}
				config := filepath.Join(env.WorkDir, filename)
				const repo = "# Repository instructions\nKeep these exactly.\n"
				if err := os.WriteFile(config, []byte(repo), 0600); err != nil {
					t.Fatal(err)
				}
				dir := [2]string{t.TempDir(), t.TempDir()}
				for i := range tasks {
					ctx := execenv.TaskContextForEnv{AgentInstructions: "only-for-" + tasks[i].ID, ChatSessionID: tasks[i].ChatSessionID, IssueID: tasks[i].IssueID}
					if _, err := tasks[i].prepareRuntimeBrief(&env, providers[i], ctx, dir[i], true); err != nil {
						t.Fatal(err)
					}
				}
				requireFileText := func(path, want string) {
					t.Helper()
					raw, err := os.ReadFile(path)
					if err != nil || string(raw) != want {
						t.Fatalf("unexpected file at %s: err=%v", path, err)
					}
				}
				for _, i := range []int{first, 1 - first} {
					task := tasks[i]
					requireFileText(config, repo)
					requireFileText(filepath.Join(task.contextDir, inPlaceBriefFilename), task.inPlaceRuntimeBrief)
					prompt := runtimeTurnPrompt(task, providers[i], nil, false, nil)
					if strings.Count(prompt, "only-for-"+task.ID) != 1 || strings.Contains(prompt, "only-for-"+tasks[1-i].ID) {
						t.Fatal("task did not receive just its own instructions")
					}
					if err := env.CleanupRuntimeBrief(providers[i]); err != nil {
						t.Fatal(err)
					}
					if err := execenv.RemoveTaskTempDir(dir[i]); err != nil {
						t.Fatal(err)
					}
				}
				requireFileText(config, repo)
			})
		}
	}
}

func TestInPlaceBriefResumeAndColdFallback(t *testing.T) {
	env := execenv.Environment{WorkDir: t.TempDir(), LocalDirectory: true}
	task := Task{ChatSessionID: "room", ChatMessage: "Continue"}
	ctx := execenv.TaskContextForEnv{ChatSessionID: "room", AgentInstructions: "policy-revision-01"}
	var ledger promptcontext.Ledger
	run := func(verified bool, temp string) (string, error) {
		t.Helper()
		task.turnContext = ledger.Begin(sessionContextScope(task), task.PriorSessionID != "")
		_, err := task.prepareRuntimeBrief(&env, "codex", ctx, temp, verified)
		p := runtimeTurnPrompt(task, "codex", nil, false, nil)
		ledger.Finish(sessionContextScope(task), "session", true, task.turnContext)
		task.PriorSessionID = "session"
		return p, err
	}
	check := func(wantInline bool) {
		t.Helper()
		p, err := run(true, t.TempDir())
		if err != nil || strings.Contains(p, ctx.AgentInstructions) != wantInline || !strings.Contains(p, inPlaceBriefFilename) {
			t.Fatalf("wrong private brief delivery: want inline=%t, err=%v", wantInline, err)
		}
		raw, err := os.ReadFile(filepath.Join(task.contextDir, inPlaceBriefFilename))
		if err != nil || !strings.Contains(string(raw), ctx.AgentInstructions) {
			t.Fatal("current recovery file does not have the instructions", err)
		}
		full := coldRuntimePrompt(task, "codex", nil, false, nil)
		if strings.Count(full, ctx.AgentInstructions) != 1 {
			t.Fatal("fresh-session fallback did not include the current brief exactly once")
		}
	}
	check(true)
	check(false)
	ctx.AgentInstructions = "policy-revision-02"
	check(true)
	check(false)
	// Simulate an unavailable recovery directory on a subsequent verified turn.
	// The complete policy must arrive even if the preceding turn had the same one.
	invalid := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(invalid, nil, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := run(true, invalid)
	if err == nil || !strings.Contains(p, ctx.AgentInstructions) || strings.Contains(p, inPlaceBriefFilename) {
		t.Fatal("failed to deliver policy inline after the recovery-file write failed")
	}
	// A remote wrapper must receive the brief over its transport each turn.
	for i := 0; i < 2; i++ {
		task := Task{turnContext: promptcontext.NewFullTurn()}
		if _, err := task.prepareRuntimeBrief(&env, "hermes", ctx, "", false); err != nil {
			t.Fatal(err)
		}
		p := runtimeTurnPrompt(task, "hermes", nil, false, nil)
		if strings.Count(p, ctx.AgentInstructions) != 1 || task.contextDir != "" || strings.Contains(p, inPlaceBriefFilename) {
			t.Fatal("remote wrapper was given inaccessible file-based guidance")
		}
	}
	if _, err := os.Stat(filepath.Join(env.WorkDir, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("task created an AGENTS.md in the repository: %v", err)
	}
}

func TestInPlaceBriefDetectsPreUpgradeInstructions(t *testing.T) {
	dir := t.TempDir()
	env := execenv.Environment{WorkDir: dir, LocalDirectory: true}
	config := filepath.Join(dir, "CLAUDE.md")
	// A mention of the marker in documentation is ordinary repository text.
	const repo = "Marker example:\n```markdown\n<!-- BEGIN MULTICA-RUNTIME (auto-managed; do not edit) -->\n# Multica Agent Runtime\n<!-- END MULTICA-RUNTIME -->\n```\n"
	if err := os.WriteFile(config, []byte(repo), 0600); err != nil {
		t.Fatal(err)
	}
	current := execenv.TaskContextForEnv{AgentInstructions: "current task"}
	task := Task{}
	if _, err := task.prepareRuntimeBrief(&env, "claude", current, t.TempDir(), true); err != nil {
		t.Fatal(err)
	}

	// Generate the exact bytes that a previous daemon wrote. It crashed before
	// cleanup. The new daemon cannot establish whether an old run still owns it.
	const original = "Project instructions\r\n"
	if err := os.WriteFile(config, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := execenv.InjectRuntimeConfig(dir, "claude", execenv.TaskContextForEnv{AgentInstructions: "previous task"}); err != nil {
		t.Fatal(err)
	}
	if brief, err := task.prepareRuntimeBrief(&env, "claude", current, t.TempDir(), true); err == nil || brief != "" || !strings.Contains(err.Error(), "older Multica instructions") {
		t.Fatalf("expected a diagnosable stale configuration error, got %v", err)
	}
	if err := env.CleanupRuntimeBrief("claude"); err != nil {
		t.Fatal(err)
	}
	if err := execenv.CleanupRuntimeConfig(dir, "claude"); err != nil { // old run relinquishes its file
		t.Fatal(err)
	}
	if _, err := task.prepareRuntimeBrief(&env, "claude", current, t.TempDir(), true); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(config)
	if err != nil || string(raw) != original {
		t.Fatal("repository instructions changed across recovery", err)
	}
}

func TestInPlaceClaudeChecksImportedLegacyBrief(t *testing.T) {
	env := execenv.Environment{WorkDir: t.TempDir(), LocalDirectory: true}
	if _, err := execenv.InjectRuntimeConfig(env.WorkDir, "codex", execenv.TaskContextForEnv{AgentInstructions: "old Codex policy"}); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(env.WorkDir, "CLAUDE.md")
	for _, tc := range []struct {
		claude string
		stale  bool
	}{
		{"@AGENTS.md\n", true},
		{"Repository guide\n\n@./AGENTS.md\n", true},
		{"```markdown\n@AGENTS.md\n```\n", false},
		{"Keep local conventions.\n", false},
	} {
		if err := os.WriteFile(config, []byte(tc.claude), 0600); err != nil {
			t.Fatal(err)
		}
		task := Task{}
		_, err := task.prepareRuntimeBrief(&env, "claude", execenv.TaskContextForEnv{}, t.TempDir(), true)
		if (err != nil) != tc.stale || err != nil && !strings.Contains(err.Error(), "AGENTS.md") {
			t.Errorf("import %q: %v", tc.claude, err)
		}
	}
}
