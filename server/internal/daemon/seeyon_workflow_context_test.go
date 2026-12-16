package daemon

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/seeyon/promptcontext"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
)

func TestAttachSeeyonWorkflowSkillOnlyForWorkflowTasks(t *testing.T) {
	ordinary := Task{Agent: &AgentData{Name: "Dev"}}
	attachSeeyonWorkflowSkill(&ordinary)
	if len(ordinary.Agent.Skills) != 0 {
		t.Fatalf("ordinary task must not receive workflow skill: %+v", ordinary.Agent.Skills)
	}

	wfTask := Task{
		Agent:          &AgentData{Name: "Dev"},
		SeeyonWorkflow: &workflowcontext.Payload{WorkflowID: "wf-1", Role: "worker", Managed: true},
	}
	attachSeeyonWorkflowSkill(&wfTask)
	if len(wfTask.Agent.Skills) != 1 || wfTask.Agent.Skills[0].Name != workflowcontext.SkillName || len(wfTask.Agent.Skills[0].Files) != 3 {
		t.Fatalf("workflow task missing expected on-demand skill: %+v", wfTask.Agent.Skills)
	}
	// Idempotent on second call.
	attachSeeyonWorkflowSkill(&wfTask)
	if len(wfTask.Agent.Skills) != 1 {
		t.Fatal("duplicate seeyon-workflow skill appended")
	}
}

func TestPrepareSeeyonWorkflowContextMaterializesAndCleansUpLocalDirectorySidecars(t *testing.T) {
	workDir := t.TempDir()
	envRoot := t.TempDir()
	env := &execenv.Environment{
		RootDir:        envRoot,
		WorkDir:        workDir,
		LocalDirectory: true,
	}
	task := Task{
		ID:    "task-wf-1",
		Agent: &AgentData{Name: "Dev"},
		SeeyonWorkflow: &workflowcontext.Payload{
			WorkflowID:     "wf-1",
			Role:           "worker",
			Managed:        true,
			Summary:        "Workflow: Demo (wf-1) | role: worker",
			PlanMarkdown:   "# Plan\nDetails here.",
			StateJSON:      `{"state":"active"}`,
			DiscussionJSON: `{"recent_comments":[]}`,
		},
	}

	prepareSeeyonWorkflowContext(env, &task, nil)

	for _, name := range []string{"plan.md", "state.json", "discussion.json"} {
		p := filepath.Join(workDir, ".multica", "workflow", name)
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected sidecar file %s to exist: %v", p, err)
		}
	}
	prompt := BuildPrompt(task, "claude")
	if !strings.Contains(prompt, ".multica/workflow/plan.md") || strings.Contains(prompt, "Server-managed workflow worker (Seeyon):") {
		t.Fatalf("unexpected prompt rendering:\n%s", prompt)
	}

	if err := execenv.CleanupSidecars(envRoot); err != nil {
		t.Fatalf("CleanupSidecars failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, ".multica")); !os.IsNotExist(err) {
		t.Fatalf("expected .multica sidecar tree to be removed on local_directory cleanup, stat err=%v", err)
	}
}

func TestPrepareSeeyonWorkflowContextAvoidsUserFileCollisionInLocalDirectory(t *testing.T) {
	workDir := t.TempDir()
	envRoot := t.TempDir()
	userFile := filepath.Join(workDir, ".multica", "workflow", "plan.md")
	if err := os.MkdirAll(filepath.Dir(userFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userFile, []byte("user-owned plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := &execenv.Environment{
		RootDir:        envRoot,
		WorkDir:        workDir,
		LocalDirectory: true,
	}
	task := Task{
		ID: "task-wf-collision",
		SeeyonWorkflow: &workflowcontext.Payload{
			WorkflowID:   "wf-2",
			Role:         "coordinator",
			Managed:      true,
			Summary:      "Workflow: Collision Test",
			PlanMarkdown: "daemon plan",
		},
	}

	prepareSeeyonWorkflowContext(env, &task, nil)

	if !strings.Contains(task.SeeyonWorkflowContext, ".multica/workflow-multica/plan.md") {
		t.Fatalf("expected collision-free sibling dir in context:\n%s", task.SeeyonWorkflowContext)
	}
	if err := execenv.CleanupSidecars(envRoot); err != nil {
		t.Fatalf("CleanupSidecars failed: %v", err)
	}
	data, err := os.ReadFile(userFile)
	if err != nil || string(data) != "user-owned plan" {
		t.Fatalf("user-owned file was damaged or deleted: %q err=%v", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(workDir, ".multica", "workflow-multica")); !os.IsNotExist(err) {
		t.Fatalf("daemon collision-free dir was not cleaned up: %v", err)
	}
}

func TestWarmWorkflowHandoffCanBeRecoveredWithoutPriorMessages(t *testing.T) {
	env := &execenv.Environment{WorkDir: t.TempDir(), RootDir: t.TempDir(), LocalDirectory: true}
	// A local project already owns the ordinary workflow path.
	userFile := filepath.Join(env.WorkDir, ".multica", "workflow", "state.json")
	if err := os.MkdirAll(filepath.Dir(userFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userFile, []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	task := Task{IssueID: "issue", SeeyonWorkflow: &workflowcontext.Payload{
		WorkflowID: "workflow", Role: "worker", Managed: true,
		Summary:      "Only upstream artifact schema-r2.csv is approved for this round.",
		PlanMarkdown: "accepted plan", StateJSON: `{"round":2}`, DiscussionJSON: `{"recent_comments":[]}`,
	}}
	var ledger promptcontext.Ledger
	scope := sessionContextScope(task)
	for i := 0; i < 2; i++ {
		// External delivery bytes can change at the same path without a
		// new plan, round, or comment on the server.
		artifact := filepath.Join(env.WorkDir, "schema-r2.csv")
		if err := os.WriteFile(artifact, []byte(fmt.Sprintf("contents-%d", i)), 0600); err != nil {
			t.Fatal(err)
		}
		task.turnContext = ledger.Begin(scope, i > 0)
		prepareSeeyonWorkflowContext(env, &task, nil)
		prompt := BuildPrompt(task, "codex")
		if !strings.Contains(prompt, "reopen the artifact") || !strings.Contains(prompt, "upstream receipt") {
			t.Errorf("turn %d allowed reuse of stale bytes behind an unchanged artifact path: %s", i, prompt)
		}
		switch i {
		case 0:
			if !strings.Contains(prompt, task.SeeyonWorkflow.Summary) {
				t.Fatal("cold start lost the approved delivery")
			}
		case 1:
			const rel = ".multica/workflow-multica/handoff.md"
			if !strings.Contains(prompt, rel) || strings.Contains(prompt, task.SeeyonWorkflow.Summary) {
				t.Fatalf("warm turn cannot recover its handoff from a compact pointer: %q", prompt)
			}
			raw, err := os.ReadFile(filepath.Join(env.WorkDir, rel))
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{task.SeeyonWorkflow.Summary, "state.json", "discussion.json", "plan.md", "references/worker.md"} {
				if !strings.Contains(string(raw), s) {
					t.Errorf("recoverable handoff missing %q", s)
				}
			}
		}
		ledger.Finish(scope, "native-session", true, task.turnContext)
		scope.Session = "native-session"
		task.PriorSessionID = scope.Session
		if err := execenv.CleanupSidecars(env.RootDir); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkflowHandoffIdentifiesChangedEvidenceAndWithdrawal(t *testing.T) {
	w := &workflowcontext.Payload{WorkflowID: "wf-74", Role: "worker", Managed: true, Revision: 41, Summary: "Stable confirmed scope for intake", PlanMarkdown: "plan", StateJSON: `{"round":1}`, DiscussionJSON: `{"artifact":"R1"}`}
	task := Task{IssueID: "current-issue", SeeyonWorkflow: w}
	env := &execenv.Environment{WorkDir: t.TempDir(), RootDir: t.TempDir(), LocalDirectory: true}
	var ledger promptcontext.Ledger
	scope := sessionContextScope(task)
	render := func() string {
		task.turnContext = ledger.Begin(scope, scope.Session != "")
		prepareSeeyonWorkflowContext(env, &task, nil)
		prompt := BuildPrompt(task, "claude")
		ledger.Finish(scope, "native-session", true, task.turnContext)
		scope.Session = "native-session"
		task.PriorSessionID = scope.Session
		if err := execenv.CleanupSidecars(env.RootDir); err != nil {
			t.Fatal(err)
		}
		return prompt
	}
	version := func(text string) string { sum := sha256.Sum256([]byte(text)); return fmt.Sprintf("%x", sum[:8]) }
	cold := render()
	for _, text := range []string{w.Summary, version(w.StateJSON), version(w.DiscussionJSON)} {
		if !strings.Contains(cold, text) {
			t.Errorf("cold workflow missing %q", text)
		}
	}
	stable := render()
	if !strings.Contains(stable, "handoff.md") || strings.Contains(stable, "Changed workflow") || strings.Contains(stable, w.Summary) {
		t.Errorf("wrong unchanged workflow: %s", stable)
	}
	w.StateJSON = `{"round":2}`
	w.DiscussionJSON = `{"artifact":"R2"}`
	changed := render()
	for _, wanted := range []string{"Changed workflow", "state.json", version(w.StateJSON), "discussion.json", version(w.DiscussionJSON), "before reusing"} {
		if !strings.Contains(changed, wanted) {
			t.Errorf("changed workflow missing %q", wanted)
		}
	}
	if strings.Contains(changed, w.Summary) || strings.Contains(changed, "plan.md") {
		t.Errorf("unchanged plan/scope repeated on a file-only delta: %s", changed)
	}
	w.DiscussionJSON = ""
	removed := render()
	if !strings.Contains(removed, "Removed workflow file: discussion.json") || strings.Contains(removed, "Changed workflow file:") {
		t.Errorf("discussion withdrawal missing: %s", removed)
	}
	// A source-controlled .multica file blocks workflow materialization.
	if err := os.WriteFile(filepath.Join(env.WorkDir, ".multica"), []byte("owned by user"), 0600); err != nil {
		t.Fatal(err)
	}
	w.StateJSON = `{"round":3}`
	missing := render()
	for _, wanted := range []string{w.Summary, "unavailable", "multica workflow get wf-74", "multica workflow execution get wf-74", "multica issue get current-issue", "frozen"} {
		if !strings.Contains(missing, wanted) {
			t.Errorf("materialization failure missing %q", wanted)
		}
	}
	if strings.Contains(missing, workflowcontext.SidecarDir+"/") {
		t.Errorf("unavailable file advertised on materialization failure: %s", missing)
	}
}

func TestResumedTaskWithoutBaselineReplacesStaleWorkflowContext(t *testing.T) {
	task := Task{IssueID: "issue", PriorSessionID: "surviving-session"}
	var ledger promptcontext.Ledger
	scope := sessionContextScope(task)
	// A native thread can survive a daemon restart while its previous workflow
	// binding has been removed. There is no saved fingerprint to withdraw.
	task.turnContext = ledger.Begin(scope, true)
	prompt := runtimeTurnPrompt(task, "codex", nil, true, nil)
	if !strings.Contains(prompt, "Discard earlier run-scoped") {
		t.Fatalf("no withdrawal on a surviving session with an unknown baseline: %s", prompt)
	}
	ledger.Finish(scope, scope.Session, true, task.turnContext)
	task.turnContext = ledger.Begin(scope, true)
	if got := runtimeTurnPrompt(task, "codex", nil, true, nil); strings.Contains(got, "Discard earlier run-scoped") {
		t.Fatal("unchanged confirmed resume repeated full-context withdrawal")
	}
	task.PriorSessionID = ""
	task.turnContext = ledger.Begin(sessionContextScope(task), false)
	if got := runtimeTurnPrompt(task, "codex", nil, true, nil); strings.Contains(got, "Discard earlier run-scoped") {
		t.Fatal("cold turn received a prior-context withdrawal")
	}
}

func TestManagedWorkerUsesHandoffAndBoardReferenceWithoutDuplicateDispatch(t *testing.T) {
	task := Task{
		IssueID: "child", ParentIssue: &ParentIssueData{ID: "parent", Identifier: "WK-1"},
		SeeyonWorkflow:        &workflowcontext.Payload{Role: "worker", WorkflowID: "plan", Managed: true},
		SeeyonWorkflowContext: "Confirmed handoff for node alpha",
		ProjectWorkflow:       &ProjectWorkflowData{Brief: "Review is available", StatusMap: true},
	}
	var ledger promptcontext.Ledger
	scope := sessionContextScope(task)
	task.turnContext = ledger.Begin(scope, false)
	prompt := BuildPrompt(task, "codex")
	for _, want := range []string{"Confirmed handoff", "only for missing context", "Board status reference only", "Review is available"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q in worker prompt", want)
		}
	}
	brief, err := execenv.InjectRuntimeConfig(t.TempDir(), "codex", execenv.TaskContextForEnv{
		IssueID: task.IssueID, SeeyonManagedRole: task.managedWorkflowRole(),
		HasProjectWorkflow: true, ProjectWorkflowStatusMap: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(brief, "server owns rounds") {
		t.Fatal("worker brief lacks the coordination boundary")
	}
	for _, unwanted := range []string{"multica issue children parent", "comment list parent", "## Sub-issue Creation", "set `in_progress` FIRST", "run its Step done command", "follow its Routes line"} {
		if strings.Contains(brief+prompt, unwanted) {
			t.Errorf("worker received competing instruction %q", unwanted)
		}
	}
	ledger.Finish(scope, "next", true, task.turnContext)
	task.PriorSessionID = "next"
	task.turnContext = ledger.Begin(sessionContextScope(task), true)
	if warm := BuildPrompt(task, "codex"); strings.Contains(warm, "issue get parent") {
		t.Fatal("resumed worker was told to read the same parent again")
	}
	ledger.Finish(sessionContextScope(task), "next", true, task.turnContext)
	detached := task
	detached.ParentIssue = nil
	detached.turnContext = ledger.Begin(sessionContextScope(detached), true)
	if !strings.Contains(BuildPrompt(detached, "codex"), "Previous workflow parent context no longer applies") {
		t.Fatal("removed parent remained a notification target on resume")
	}
	task.ProjectWorkflow = &ProjectWorkflowData{Brief: "Step done: run a second handoff"}
	if taskHasProjectWorkflow(task) || buildProjectWorkflowBlock(task) != "" {
		t.Fatal("legacy step command exposed on a managed node")
	}
	task.SeeyonWorkflow = nil
	task.PriorSessionID = ""
	task.turnContext = nil
	if ordinary := BuildPrompt(task, "codex"); !strings.Contains(ordinary, "multica issue children parent") || !strings.Contains(ordinary, "Step done: run a second handoff") {
		t.Fatal("ordinary child lost its parent and project workflow")
	}
}

func TestManagedIssueRoleAndMemoryOnNativeResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	for _, role := range []string{"worker", "coordinator"} {
		t.Run(role, func(t *testing.T) {
			d, _, closeServer := newLeaderReuseTestDaemon(t)
			defer closeServer()
			dir := t.TempDir()
			writeTestExecutable(t, d.cfg.Agents["claude"].Path, []byte(`#!/bin/sh
set -eu
IFS= read -r request
printf '%s' "$request" > "$CAPTURE/prompt"
cat CLAUDE.md > "$CAPTURE/brief"
printf '%s\n' '{"type":"system","session_id":"native-session"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"native-session","result":"done"}'
`))
			const marker = "Always verify the active build."
			memory := agentmemory.Bundle{
				Format: agentmemory.Format, WorkspaceID: uuid.NewString(), AgentID: uuid.NewString(),
				CapturedAt: time.Now().UTC().Format(time.RFC3339Nano),
				Entries:    []agentmemory.Entry{{ID: uuid.NewString(), Kind: "rule", Title: "Verification", Scope: "listing", LoadMode: "always", Selected: true, Content: marker, Checksum: agentmemory.Digest(marker)}},
			}
			var prior TaskResult
			var delivered *agentmemory.PriorDelivery
			for round := range 2 {
				task := leaderReuseTestTask(uuid.NewString())
				task.AgentID, task.Agent.ID, task.WorkspaceID = memory.AgentID, memory.AgentID, memory.WorkspaceID
				task.IsLeaderTask = false
				task.Agent.CustomEnv = map[string]string{"CAPTURE": dir}
				task.TriggerCommentID, task.TriggerCommentContent = "trigger", "Report current status."
				task.PriorSessionID, task.PriorWorkDir = prior.SessionID, prior.WorkDir
				task.ParentIssue = &ParentIssueData{ID: "parent", Identifier: "WK-1"}
				task.SeeyonWorkflow = &workflowcontext.Payload{WorkflowID: "wf", Managed: true, Role: role, Summary: "Frozen scope", PlanMarkdown: "Current plan"}
				task.ProjectWorkflow = &ProjectWorkflowData{Brief: "Step done: dispatch another handler"}
				memory.TaskID = task.ID
				memory.Seal()
				task.SeeyonMemory, task.SeeyonMemoryPrior = &memory, delivered
				result, err := d.runTask(t.Context(), task, "claude", 0, d.logger)
				if err != nil || result.Status != "completed" || result.SessionID == "" {
					t.Fatalf("runTask: %s %v %s", result.Status, err, result.Comment)
				}
				prior, delivered = result, agentmemory.BuildPriorDelivery(memory)
				read := func(name string) string {
					t.Helper()
					data, err := os.ReadFile(filepath.Join(dir, name))
					if err != nil {
						t.Fatal(err)
					}
					return string(data)
				}
				brief, prompt := read("brief"), read("prompt")
				for _, conflict := range []string{"issue children parent", "comment list parent", "## Sub-issue Creation", "dispatch another handler", "set `in_progress` FIRST", "run its Step done command"} {
					if strings.Contains(brief+prompt, conflict) {
						t.Errorf("turn %d received conflicting instruction %q", round, conflict)
					}
				}
				if strings.Contains(brief, "notify the parent coordinator") != (role == "worker") ||
					strings.Contains(brief, "leave execution unchanged") != (role == "coordinator") {
					t.Errorf("turn %d received the wrong role instructions", round)
				}
				if round == 0 {
					if strings.Count(prompt, marker) != 1 || !strings.Contains(prompt, "references/"+role+".md") {
						t.Error("initial prompt missing the current role or verified memory")
					}
				} else if strings.Contains(prompt, marker) || strings.Contains(prompt, "issue get parent") || !strings.Contains(prompt, "unchanged from previous turn") || !strings.Contains(prompt, "handoff.md") {
					t.Error("resume lost recovery pointers or repeated unchanged context")
				}
				t.Logf("turn %d: brief=%d provider request=%d bytes", round, len(brief), len(prompt))
			}
		})
	}
}
