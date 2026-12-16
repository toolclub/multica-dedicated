package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const compactFollowupScope = "Use the approved scope from the original requirement."

func setCompactWorkflowClaimScope(t *testing.T, op workflows.WorkflowOperation) {
	t.Helper()
	dbfx.Exec(t, `UPDATE seeyon_workflow_execution SET graph=jsonb_set(graph, '{compact_issue_brief}', 'true'), request_context=$2 WHERE document_id=$1`, op.DocumentID, compactFollowupScope)
}

func claimCompactWorkflowFollowup(t *testing.T, task db.AgentTaskQueue) AgentTaskResponse {
	t.Helper()
	ctx := context.Background()
	claimed, err := testHandler.TaskService.ClaimTask(ctx, task.AgentID)
	if err != nil || claimed == nil || claimed.ID != task.ID {
		t.Fatalf("failed to claim workflow follow-up: %+v / %v", claimed, err)
	}
	runtime, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	req := newOwnerDaemonRequest(http.MethodPost, "/claim", nil)
	response, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, claimed, runtime, uuidToString(task.RuntimeID), testWorkspaceID)
	if failure != nil {
		t.Fatalf("daemon delivery rejected workflow follow-up: %+v", failure)
	}
	return response
}

func TestSeeyonWorkflowNativeRetryUsesCurrentSourceRound(t *testing.T) {
	for _, state := range []string{"running", "review", "blocked", "accepted"} {
		t.Run(state, func(t *testing.T) {
			op, agent := managedWakeupFixture(t, false)
			setCompactWorkflowClaimScope(t, op)
			ctx := context.Background()
			status, reason := "in_progress", ""
			if state == "review" {
				status = "in_review"
			} else if state == "blocked" {
				reason = "workflow_run_failed"
			} else if state == "accepted" {
				status = "done"
				dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET state='completed' WHERE document_id=$1", op.DocumentID)
			}
			dbfx.Exec(t, "UPDATE issue SET status=$2 WHERE id=$1", op.IssueID, status)
			dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state=$2,reason=$3 WHERE document_id=$1", op.DocumentID, state, reason)
			source := dbfx.Task(t, uuidToString(agent.ID), testutil.Cols{"runtime_id": uuidToString(agent.RuntimeID), "issue_id": uuidToString(op.IssueID), "status": "failed", "originator_user_id": testUserID, "accountable_user_id": testUserID})
			if state == "accepted" {
				if err := testHandler.Queries.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: parseUUID(source), WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID, Round: 1, DispatchEpoch: 1}); err != nil {
					t.Fatal(err)
				}
			} else if err := testHandler.Queries.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: parseUUID(source), WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID, Round: 1, DispatchEpoch: 1}); err != nil {
				t.Fatal(err)
			}
			dbfx.Exec(t, "UPDATE seeyon_workflow_node SET run_id=$2 WHERE document_id=$1", op.DocumentID, source)
			req := withURLParam(newRequest("POST", "/api/issues/"+uuidToString(op.IssueID)+"/rerun", map[string]any{"task_id": source}), "id", uuidToString(op.IssueID))
			var response struct {
				ID string `json:"id"`
			}
			testutil.Call(t, testHandler.RerunIssue, req).Want(202).JSON(&response)
			task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(response.ID))
			if err != nil {
				t.Fatal(err)
			}
			if task.RerunOfTaskID != parseUUID(source) {
				t.Fatal("native rerun lost its named source")
			}
			binding, err := testHandler.Queries.SeeyonGetWorkflowRun(ctx, task.ID)
			if err != nil || binding.Round != 1 || binding.DispatchEpoch != 1 || binding.Supplemental != (state == "accepted") {
				t.Fatalf("native retry adopted wrong purpose/round: %+v %v", binding, err)
			}
			claimed := claimCompactWorkflowFollowup(t, task)
			if !strings.Contains(claimed.HandoffNote, "<workflow_delivery_handoff>") || !strings.Contains(claimed.HandoffNote, compactFollowupScope) {
				t.Fatalf("manual rerun lost its confirmed workflow scope: %q", claimed.HandoffNote)
			}
			current, err := testHandler.Queries.GetIssue(ctx, op.IssueID)
			if err != nil || (state == "accepted" && current.Status != "done") {
				t.Fatal("supplemental retry reopened accepted work")
			}
		})
	}
}

func TestSeeyonWorkflowNativeRetryRejectsStaleSourceWithoutCancellingNewWork(t *testing.T) {
	op, agent := managedWakeupFixture(t, false)
	ctx := context.Background()
	old := dbfx.Task(t, uuidToString(agent.ID), testutil.Cols{"runtime_id": uuidToString(agent.RuntimeID), "issue_id": uuidToString(op.IssueID), "status": "completed"})
	current := dbfx.Task(t, uuidToString(agent.ID), testutil.Cols{"runtime_id": uuidToString(agent.RuntimeID), "issue_id": uuidToString(op.IssueID), "status": "queued"})
	for _, item := range []struct {
		id    string
		round int32
	}{{old, 1}, {current, 2}} {
		if err := testHandler.Queries.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: parseUUID(item.id), WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID, Round: item.round, DispatchEpoch: int64(item.round)}); err != nil {
			t.Fatal(err)
		}
	}
	dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='running',round=2,dispatch_epoch=2,run_id=$2 WHERE document_id=$1", op.DocumentID, current)
	req := withURLParam(newRequest("POST", "/api/issues/"+uuidToString(op.IssueID)+"/rerun", map[string]any{"task_id": old}), "id", uuidToString(op.IssueID))
	var refusal map[string]any
	testutil.Call(t, testHandler.RerunIssue, req).Want(409).JSON(&refusal)
	if refusal["code"] != "workflow_rerun_source_changed" {
		t.Fatalf("missing stale-source recovery guidance: %+v", refusal)
	}
	// The same source-scope filter protects the separate native pending-slot
	// cancellation statement if replan committed after its earlier preflight.
	rows, err := testHandler.Queries.SeeyonCancelPendingWorkflowRerunTasks(ctx, db.SeeyonCancelPendingWorkflowRerunTasksParams{IssueID: op.IssueID, AgentID: agent.ID, SourceTaskID: parseUUID(old)})
	if err != nil || len(rows) != 0 {
		t.Fatalf("stale source cleared a newer pending slot: %+v %v", rows, err)
	}
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(current))
	if err != nil || task.Status != "queued" {
		t.Fatalf("new round was cancelled: %s %v", task.Status, err)
	}
}

func TestSeeyonWorkflowNativeRetryCannotStartWaitingFormalNode(t *testing.T) {
	op, agent := managedWakeupFixture(t, false)
	ctx := context.Background()
	dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='waiting' WHERE document_id=$1", op.DocumentID)
	source := dbfx.Task(t, uuidToString(agent.ID), testutil.Cols{"runtime_id": uuidToString(agent.RuntimeID), "issue_id": uuidToString(op.IssueID), "status": "failed"})
	if err := testHandler.Queries.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: parseUUID(source), WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID, Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	req := withURLParam(newRequest("POST", "/api/issues/"+uuidToString(op.IssueID)+"/rerun", map[string]any{"task_id": source}), "id", uuidToString(op.IssueID))
	testutil.Call(t, testHandler.RerunIssue, req).Want(409)
	if count := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE rerun_of_task_id=$1", source); count != 0 {
		t.Fatal("waiting node was started through native rerun")
	}
}
