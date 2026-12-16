package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/promptcontext"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
)

// A Cursor protocol wrapper forwards only stdin to a process in another
// directory. Neither the initial turn nor its verifier can read daemon sidecars.
func TestRemoteCursorReceivesFrozenWorkflowAndGuidance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper")
	}
	d, _, closeServer := newLeaderReuseTestDaemon(t)
	defer closeServer()
	dir := t.TempDir()
	bin := filepath.Join(dir, "cursor-wrapper")
	writeTestExecutable(t, bin, []byte(`#!/bin/sh
set -eu
cd "$REMOTE_DIR"
test ! -e .multica/workflow
out=request
if test -f "$out"; then out=verification; fi
cat > "$out"
printf '%s\n' "$@" > "$out.argv"
printf '%s\n' '{"type":"system","subtype":"init","session_id":"cursor-session"}'
printf '%s\n' '{"type":"result","subtype":"success","session_id":"cursor-session","result":"checked"}'
`))
	task := leaderReuseTestTask("remote-workflow")
	d.runtimeIndex[task.RuntimeID] = Runtime{ID: task.RuntimeID, Provider: "cursor", ProfileID: "remote"}
	d.recordProfileLaunch("remote", bin, "1.0.0", nil)
	task.WorkflowCompletionCheck = "ba87872d-44b6-44c6-bf32-4655a9699de6"
	wf := &workflowcontext.Payload{
		WorkflowID: task.WorkflowCompletionCheck, Role: "worker", Managed: true, NeedsRecovery: true, Revision: 4,
		Summary:        "Use the claim at round four.",
		PlanMarkdown:   "  approved frozen plan\nwith trailing spaces  \n",
		StateJSON:      "{\n  \"round\": 4, \"proof\": \"" + strings.Repeat("本", 64<<10) + "\"\n}\n",
		DiscussionJSON: "{ \"receipt\": \"only in original claim\" }",
	}
	task.SeeyonWorkflow = wf
	task.Agent.SystemInstructions = "Unique product ownership rule."
	task.Agent.Instructions = strings.Repeat("Do not publish preliminary results.\n", 400)
	task.WorkspaceContext = "read the settled ledger before issuing a conclusion"
	task.ProjectDescription = "a private scope bound to the current request"
	task.Agent.CustomEnv = map[string]string{"REMOTE_DIR": dir}
	result, err := d.runTask(t.Context(), task, "cursor", 0, d.logger)
	if err != nil || result.Status != "completed" {
		t.Fatalf("runTask: %s %v", result.Status, err)
	}
	for _, name := range []string{"request", "verification"} {
		in, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		argv, err := os.ReadFile(filepath.Join(dir, name+".argv"))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"## Important: Always Use the `multica` CLI", wf.Summary, wf.PlanMarkdown, wf.StateJSON, wf.DiscussionJSON, task.Agent.SystemInstructions, task.Agent.Instructions, task.WorkspaceContext, task.ProjectDescription, strings.TrimSpace(workflowcontext.ManagedWorkerCapability), strings.TrimSpace(workflowcontext.ManagedRecoveryCapability)} {
			if strings.Count(string(in), want) != 1 || strings.Contains(string(argv), want) {
				t.Errorf("%s failed stream delivery of %d bytes", name, len(want))
			}
		}
		if strings.Contains(string(in), workflowcontext.SidecarDir+"/") || strings.Contains(string(in), "Current task context directory:") {
			t.Errorf("%s references host-only files", name)
		}
	}
}

func TestArgvOnlyCustomRuntimeRefusesUnreachableContext(t *testing.T) {
	for _, provider := range []string{"antigravity", "deveco"} {
		t.Run(provider, func(t *testing.T) {
			task := Task{}
			ctx := execenv.TaskContextForEnv{}
			if err := budgetTaskContext(t.TempDir(), &task, &ctx, provider, true); err != nil {
				t.Fatalf("ordinary task: %v", err)
			}
			ctx.WorkspaceContext = "short mandatory guidance"
			if err := budgetTaskContext(t.TempDir(), &task, &ctx, provider, true); err == nil {
				t.Fatal("custom argv-only profile accepted host-only instructions")
			}
			ctx.WorkspaceContext = strings.Repeat("x", 9<<10)
			if err := budgetTaskContext(t.TempDir(), &task, &ctx, provider, true); err == nil || task.contextDir != "" {
				t.Fatal("custom argv-only profile accepted host-only overflow")
			}
			ctx.WorkspaceContext = ""
			task.SeeyonWorkflow = &workflowcontext.Payload{PlanMarkdown: "scoped dispatch"}
			if err := budgetTaskContext(t.TempDir(), &task, &ctx, provider, true); err == nil {
				t.Fatal("custom argv-only profile accepted host-only frozen handoff")
			}
			if err := budgetTaskContext(t.TempDir(), &task, &ctx, provider, false); err != nil {
				t.Fatalf("local argv-only runtime: %v", err)
			}
		})
	}
}

func TestStreamedWorkflowUsesCurrentDispatchOnWarmAndFreshTurns(t *testing.T) {
	wf := &workflowcontext.Payload{WorkflowID: "workflow", Managed: true, Role: "coordinator", PlanMarkdown: "approved current plan", StateJSON: `{"issued":"A"}`, DiscussionJSON: "receipt from dispatch A"}
	task := Task{IssueID: "issue", SeeyonWorkflow: wf, streamTaskContext: true}
	prepareSeeyonWorkflowContext(nil, &task, nil)
	initial := runtimeTurnPrompt(task, "hermes", nil, false, nil)
	if !strings.Contains(initial, wf.DiscussionJSON) {
		t.Fatal("initial dispatch lost its receipt")
	}
	oldState, oldDiscussion := wf.StateJSON, wf.DiscussionJSON
	wf.StateJSON, wf.DiscussionJSON = `{"issued":"B"}`, ""
	task.PriorSessionID = "native-session"
	task.turnContext = promptcontext.NewFullTurn()
	prepareSeeyonWorkflowContext(nil, &task, nil)
	for _, prompt := range []string{runtimeTurnPrompt(task, "hermes", nil, false, nil), coldRuntimePrompt(task, "hermes", nil, false, nil)} {
		if !strings.Contains(prompt, wf.StateJSON) || !strings.Contains(prompt, wf.PlanMarkdown) || !strings.Contains(prompt, strings.TrimSpace(workflowcontext.ManagedCoordinatorCapability)) {
			t.Fatal("updated dispatch lost current state, plan or coordinator rules")
		}
		for _, stale := range []string{oldState, oldDiscussion, workflowcontext.SidecarDir, "references/recovery.md", strings.TrimSpace(workflowcontext.ManagedWorkerCapability)} {
			if strings.Contains(prompt, stale) {
				t.Errorf("unexpected stale or irrelevant context: %.80s", stale)
			}
		}
	}
}

func TestStreamedBriefReplacesPriorPrivateCheckoutContext(t *testing.T) {
	env := &execenv.Environment{WorkDir: t.TempDir()}
	instructions := filepath.Join(env.WorkDir, "AGENTS.md")
	const projectRules = "# Repository rules\nKeep this file intact.\n"
	if err := os.WriteFile(instructions, []byte(projectRules), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := execenv.InjectRuntimeConfig(env.WorkDir, "cursor", execenv.TaskContextForEnv{AgentName: "Previous Agent"}); err != nil {
		t.Fatal(err)
	}
	task := Task{streamTaskContext: true}
	brief, err := task.prepareRuntimeBrief(env, "cursor", execenv.TaskContextForEnv{AgentName: "Current Agent"}, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(instructions)
	if err != nil || string(b) != projectRules {
		t.Fatalf("previous generated brief still in checkout or repo rules changed: %v", err)
	}
	for _, prompt := range []string{runtimeTurnPrompt(task, "cursor", nil, false, nil), coldRuntimePrompt(task, "cursor", nil, false, nil)} {
		if !strings.Contains(brief, "Current Agent") || strings.Count(prompt, brief) != 1 || strings.Contains(prompt, "Previous Agent") || strings.Contains(prompt, "runtime-brief.md") {
			t.Fatal("protocol input lacks exactly one current full brief")
		}
	}
}
