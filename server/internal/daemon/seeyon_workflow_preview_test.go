package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/promptcontext"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
)

func TestLargeWorkflowCoordinatorPromptBudget(t *testing.T) {
	env := &execenv.Environment{WorkDir: t.TempDir(), RootDir: t.TempDir()}
	status := workflows.ExecutionStatus{State: "active", Version: 3, Generation: 1, Blocker: strings.Repeat("upstream error; ", 1024)}
	for i := range 200 {
		status.Nodes = append(status.Nodes, workflows.ExecutionNode{
			NodeID: fmt.Sprintf("lane-%03d", i), State: workflows.NodeAccepted, Round: 1,
			IssueID: fmt.Sprintf("10000000-0000-4000-8000-%012d", i), AllowedActions: []string{"rework"},
		})
	}
	status.Nodes[198].State = workflows.NodeBlocked
	status.Nodes[198].Reason = strings.Repeat("上游产物已变化", 120)
	status.Nodes[198].AllowedActions = []string{"rework", "takeover", "retry"}
	status.Nodes[199].State = workflows.NodeReview
	status.Nodes[199].AllowedActions = []string{"accept", "rework"}
	task := Task{IssueID: "issue", WorkspaceID: "workspace", Agent: &AgentData{Name: "Coordinator"}}
	const workflowID = "11111111-1111-4111-8111-111111111111"
	var ledger promptcontext.Ledger
	render := func() string {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"execution": status})
		if err != nil {
			t.Fatal(err)
		}
		task.SeeyonWorkflow = &workflowcontext.Payload{
			WorkflowID: workflowID, Role: "coordinator", Managed: true, Revision: 3,
			Summary:   workflows.FormatManagedSummaryV2("Dispatch", workflowID, 3, "coordinator", "V8", &status, "", "", false),
			StateJSON: string(raw), PlanMarkdown: "Dispatch work after acceptance",
		}
		key := sessionContextScope(task)
		task.turnContext = ledger.Begin(key, task.PriorSessionID != "")
		prepareSeeyonWorkflowContext(env, &task, nil)
		prompt := runtimeTurnPrompt(task, "codex", nil, false, nil)
		ledger.Finish(key, "native-session", true, task.turnContext)
		task.PriorSessionID = "native-session"
		stored, err := os.ReadFile(filepath.Join(env.WorkDir, filepath.Dir(task.workflowHandoffPath), "state.json"))
		if err != nil || string(stored) != string(raw) {
			t.Fatalf("incomplete frozen workflow state: %v", err)
		}
		return prompt
	}
	cold := render()
	if len(cold) > 2450 || !strings.Contains(cold, "lane-198: state=blocked") || !strings.Contains(cold, "lane-199: state=review") ||
		strings.Contains(cold, "lane-150") || !strings.Contains(cold, "196 more") || !strings.Contains(cold, "execution.blocker") {
		t.Fatalf("invalid cold coordinator preview (%d bytes):\n%s", len(cold), cold)
	}
	warm := render()
	if len(warm) > 850 || strings.Contains(warm, "lane-199") || !strings.Contains(warm, "handoff.md") {
		t.Fatalf("invalid unchanged coordinator preview (%d bytes):\n%s", len(warm), warm)
	}
	// A change outside the preview still invalidates the full state on disk.
	status.Nodes[150].Round++
	offscreen := render()
	if len(offscreen) > 1050 || !strings.Contains(offscreen, "Changed workflow file:") || !strings.Contains(offscreen, "state.json") {
		t.Fatalf("unlisted node change lost (%d bytes):\n%s", len(offscreen), offscreen)
	}
	status.Nodes[150].State = workflows.NodeReview
	status.Nodes[150].AllowedActions = []string{"accept", "rework"}
	changed := render()
	if len(changed) > 2450 || !strings.Contains(changed, "lane-150: state=review round=2") || !strings.Contains(changed, "Changed workflow file:") {
		t.Fatalf("changed coordinator preview lost (%d bytes):\n%s", len(changed), changed)
	}
	t.Logf("coordinator prompt bytes: cold=%d unchanged=%d unlisted_change=%d new_review=%d", len(cold), len(warm), len(offscreen), len(changed))
}
