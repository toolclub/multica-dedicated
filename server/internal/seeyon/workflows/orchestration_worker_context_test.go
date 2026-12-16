package workflows

import (
	"context"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestManagedWorkerRoleDoesNotBecomeCoordinatorPermission(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	taskID := f.Task(t, str(f.agent), testutil.Cols{"runtime_id": str(f.runtime), "issue_id": str(f.issue), "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(taskID), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	task, err := f.q.GetAgentTask(ctx, uid(taskID))
	if err != nil {
		t.Fatal(err)
	}
	text, err := TaskContext(ctx, f.q, task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `role="worker"`) || !strings.Contains(text, "actual files/links, tested version and results") || !strings.Contains(text, "real platform mention") {
		t.Fatalf("worker lost delivery/handoff instructions: %s", text)
	}
	if strings.Contains(text, "Before first execution, turn the user's goal") {
		t.Fatal("ordinary worker received whole-workflow planning duties")
	}
	if !strings.Contains(text, "retain the same authorized workflow controls") {
		t.Fatal("worker role removed coordination capability")
	}
	doc := mustWorkflow(t, f.q, f.ws, f.document)
	if !taskMayCoordinateExecution(ctx, f.q, task.ID, doc) {
		t.Fatal("worker prompt classification became a write-permission gate")
	}
}

// One agent may coordinate the whole plan and also own a delivery. The
// durable run binding controls its instructions, not its authority to act.
func TestCoordinatorExecutingOwnNodeHasWorkerContext(t *testing.T) {
	for _, identity := range []string{"mika", "parent-agent"} {
		for _, first := range []string{"legacy", "v2"} {
			t.Run(identity+"/"+first, func(t *testing.T) {
				f := setupManagedGuard(t)
				ctx := t.Context()
				doc := mustWorkflow(t, f.q, f.ws, f.document)
				if identity == "mika" {
					f.Exec(t, "UPDATE agent SET system_key='mika' WHERE id=$1", f.agent)
				} else {
					f.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", doc.IssueID, f.agent)
				}
				taskID := uid(f.Task(t, str(f.agent), testutil.Cols{"runtime_id": str(f.runtime), "issue_id": str(f.issue), "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user}))
				if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: taskID, WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
					t.Fatal(err)
				}
				task, err := f.q.GetAgentTask(ctx, taskID)
				if err != nil {
					t.Fatal(err)
				}
				legacy := func() {
					t.Helper()
					text, err := TaskContext(ctx, f.q, task)
					if err != nil || !strings.Contains(text, `role="worker"`) || strings.Contains(text, `role="coordinator"`) {
						t.Fatalf("delivery role in legacy briefing, want worker: %v", err)
					}
				}
				v2 := func() {
					t.Helper()
					payload, err := TaskContextV2(ctx, f.q, task)
					if err != nil || payload == nil || !payload.Managed || payload.Role != "worker" {
						t.Fatalf("delivery role in compact briefing, want worker: %v", err)
					}
				}
				if first == "legacy" {
					legacy()
					v2()
				} else {
					v2()
					legacy()
				}
				if allowed, err := coordinatingStatusTask(ctx, f.q, taskID, uid(f.ws), f.document); err != nil || !allowed {
					t.Fatalf("worker briefing changed delegated status authority: %v", err)
				}
			})
		}
	}
}

func TestMikaOnChildStillGetsCoordinatorContext(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	mika := f.Agent(t, "Mika", str(f.runtime), testutil.Cols{"system_key": "mika"})
	taskID := f.Task(t, mika, testutil.Cols{"runtime_id": str(f.runtime), "issue_id": str(f.issue), "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
	if err := f.q.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: uid(taskID), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	task, err := f.q.GetAgentTask(ctx, uid(taskID))
	if err != nil {
		t.Fatal(err)
	}
	text, err := TaskContext(ctx, f.q, task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `role="coordinator"`) || !strings.Contains(text, "Server-managed workflow collaboration") {
		t.Fatal("Mika child discussion lost coordination instructions")
	}
	payload, err := TaskContextV2(ctx, f.q, task)
	if err != nil || payload == nil || payload.Role != "coordinator" {
		t.Fatalf("Mika discussion lost coordination role on redelivery: %v", err)
	}
}

func TestManagedWorkerCapturesLatestMergedReworkNotesOnce(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	doc := mustWorkflow(t, f.q, f.ws, f.document)
	g, err := DecodeGraph(doc.Graph)
	if err != nil {
		t.Fatal(err)
	}
	contextText := mergeWorkflowReworkContext("Pinned goal", "", g, []db.SeeyonWorkflowNode{f.node}, map[string][]string{"work": {"Second reviewer: include validation evidence"}})
	f.Exec(t, "UPDATE seeyon_workflow_execution SET request_context=$2 WHERE document_id=$1", f.document, contextText)
	taskID := f.Task(t, str(f.agent), testutil.Cols{"runtime_id": str(f.runtime), "issue_id": str(f.issue), "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(taskID), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	task, err := f.q.GetAgentTask(ctx, uid(taskID))
	if err != nil {
		t.Fatal(err)
	}
	first, err := TaskContext(ctx, f.q, task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first, "<workflow_current_rework>") || !strings.Contains(first, "Second reviewer: include validation evidence") || strings.Contains(first, reworkNotesStart) {
		t.Fatal("worker missed its latest correction or received internal whole-workflow metadata")
	}
	later := mergeWorkflowReworkContext("Later goal", contextText, g, []db.SeeyonWorkflowNode{f.node}, map[string][]string{"work": {"A later request must not mutate an already captured run"}})
	f.Exec(t, "UPDATE seeyon_workflow_execution SET request_context=$2 WHERE document_id=$1", f.document, later)
	repeated, err := TaskContext(ctx, f.q, task)
	if err != nil || repeated != first {
		t.Fatal("redelivery changed the running task's original inputs")
	}
}
