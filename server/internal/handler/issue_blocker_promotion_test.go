package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestBlockedRerunPreservesQueuedAssignmentAndHandoff(t *testing.T) {
	const note = "Only the login flow."
	blocker := blockerTestIssue(t, map[string]any{"status": "todo"})
	issue := blockerTestIssue(t, map[string]any{"status": "todo"})
	updateIssueForTest(t, issue.ID, map[string]any{
		"assignee_type": "agent", "assignee_id": seededReadyAgentID(t), "handoff_note": note,
	}).Want(http.StatusOK)
	updateIssueForTest(t, issue.ID, map[string]any{"blocked_by": []string{blocker.ID}}).Want(http.StatusOK)
	var taskID string
	dbfx.QueryRow(t, "SELECT id::text FROM agent_task_queue WHERE issue_id=$1 AND status='queued' AND handoff_note=$2", issue.ID, note).Scan(&taskID)
	req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issue.ID+"/rerun", map[string]any{}), "id", issue.ID)
	resp := testutil.Call(t, testHandler.RerunIssue, req).Want(http.StatusBadRequest)
	if msg := resp.Map()["error"]; msg != service.ErrIssueHasBlockers.Error() {
		t.Fatalf("unexpected rerun refusal: %v", msg)
	}
	updateIssueForTest(t, blocker.ID, map[string]any{"status": "done"}).Want(http.StatusOK)
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	if err := svc.TickWorkspaces(t.Context(), parseUUID(testWorkspaceID)); err != nil {
		t.Fatal(err)
	}
	tasks, err := testHandler.Queries.ListTasksByIssue(t.Context(), parseUUID(issue.ID))
	if err != nil || len(tasks) != 1 || uuidToString(tasks[0].ID) != taskID || tasks[0].Status != "queued" || tasks[0].HandoffNote.String != note {
		t.Fatalf("blocked rerun replaced the queued handoff: tasks=%d err=%v", len(tasks), err)
	}
}

func TestNamedRerunRetainsPendingAssignmentHandoffWhileBlocked(t *testing.T) {
	const note = "Review the login flow before delivery."
	agent := seededReadyAgentID(t)
	blocker := blockerTestIssue(t, map[string]any{"status": "todo"})
	issue := blockerTestIssue(t, map[string]any{"status": "todo"})
	updateIssueForTest(t, issue.ID, map[string]any{
		"assignee_type": "agent", "assignee_id": agent, "handoff_note": note,
	}).Want(http.StatusOK)
	updateIssueForTest(t, issue.ID, map[string]any{"blocked_by": []string{blocker.ID}}).Want(http.StatusOK)
	pending, err := testHandler.Queries.ListTasksByIssue(t.Context(), parseUUID(issue.ID))
	if err != nil || len(pending) != 1 {
		t.Fatalf("queued assignments=%d err=%v", len(pending), err)
	}
	source := dbfx.Task(t, agent, testutil.Cols{
		"runtime_id": pending[0].RuntimeID, "issue_id": issue.ID, "status": "completed",
	})
	req := withURLParam(newRequest(http.MethodPost, "/api/tasks/"+source+"/rerun", nil), "taskId", source)
	var result struct{ ID string }
	testutil.Call(t, testHandler.RerunTaskByUser, withChatTestWorkspaceCtx(t, req)).Want(http.StatusAccepted).JSON(&result)
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(result.ID))
	if err != nil || task.Status != "queued" || task.RerunOfTaskID != parseUUID(source) || task.HandoffNote.String != note {
		t.Fatalf("named retry lost the assigned work: status=%s note=%q err=%v", task.Status, task.HandoffNote.String, err)
	}
}

func TestIssueBlockerBacklogPromotionIsConsumedOnce(t *testing.T) {
	seedTestCatalog(t)
	agent := seededReadyAgentID(t)
	prerequisite := blockerTestIssue(t, map[string]any{"status": "todo"})
	issue := blockerTestIssue(t, map[string]any{"status": "backlog", "blocked_by": []string{prerequisite.ID}, "assignee_type": "agent", "assignee_id": agent})
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	tick := func() {
		t.Helper()
		if err := svc.TickWorkspaces(context.Background(), parseUUID(testWorkspaceID)); err != nil {
			t.Fatal(err)
		}
	}
	updateIssueForTest(t, prerequisite.ID, map[string]any{"status": "done"}).Want(200)
	tick()
	updateIssueForTest(t, issue.ID, map[string]any{"status": "todo"}).Want(200)
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue.ID); n != 1 {
		t.Fatalf("promotion queued %d runs, want one", n)
	}
	var taskID string
	dbfx.QueryRow(t, "SELECT id::text FROM agent_task_queue WHERE issue_id=$1", issue.ID).Scan(&taskID)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='dispatched' WHERE id=$1", taskID)
	task, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.JoinWaitingWakeups(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", taskID)
	updateIssueForTest(t, issue.ID, map[string]any{"status": "in_review"}).Want(200)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE issue_id=$1", issue.ID)
	tick()
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue.ID); n != 1 {
		t.Fatalf("completed promotion was dispatched again: got %d runs, want one", n)
	}
}
