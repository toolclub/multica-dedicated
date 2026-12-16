package handler

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestWorkflowSquadLeaderMentionsMembersOnTheSameIssue(t *testing.T) {
	op, leader := managedWakeupFixture(t, true)
	ctx := context.Background()
	q := testHandler.Queries
	squad := op.Node.Assignee.ID
	frontend := dbfx.Agent(t, "Frontend collaborator", uuidToString(leader.RuntimeID))
	backend := dbfx.Agent(t, "Backend collaborator", uuidToString(leader.RuntimeID))
	for _, worker := range []string{frontend, backend} {
		dbfx.InsertNoID(t, "squad_member", testutil.Cols{"squad_id": squad, "member_type": "agent", "member_id": worker, "role": "member"}, "squad_id=$1 AND member_id=$2", squad, worker)
	}
	dbfx.Exec(t, "UPDATE issue SET status='in_progress' WHERE id=$1", op.IssueID)
	dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='running' WHERE document_id=$1", op.DocumentID)
	source := dbfx.Task(t, uuidToString(leader.ID), testutil.Cols{"runtime_id": uuidToString(leader.RuntimeID), "issue_id": uuidToString(op.IssueID), "status": "running", "is_leader_task": true, "squad_id": squad, "originator_user_id": testUserID, "accountable_user_id": testUserID})
	if err := q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: parseUUID(source), WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID, Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	content := "[@Frontend](mention://agent/" + frontend + ") [@Backend](mention://agent/" + backend + ") implement your parts on this same Issue; keep comments and MR links here."
	request := withURLParam(newRequest("POST", "/api/issues/"+uuidToString(op.IssueID)+"/comments", map[string]any{"content": content}), "id", uuidToString(op.IssueID))
	request.Header.Set("X-Actor-Source", "task_token")
	request.Header.Set("X-Agent-ID", uuidToString(leader.ID))
	request.Header.Set("X-Task-ID", source)
	var response struct {
		ID string `json:"id"`
	}
	testutil.Call(t, testHandler.CreateComment, request).Want(201).JSON(&response)
	for _, worker := range []string{frontend, backend} {
		var taskID string
		if err := testPool.QueryRow(ctx, "SELECT id::text FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3", op.IssueID, worker, response.ID).Scan(&taskID); err != nil {
			t.Fatalf("same-Issue squad mention did not queue member: %v", err)
		}
		task, err := q.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		if err := workflows.GuardManagedTaskClaim(ctx, q, task); err != nil {
			t.Fatalf("member could not claim same-Issue work: %v", err)
		}
		binding, err := q.SeeyonGetWorkflowRun(ctx, task.ID)
		if err != nil || binding.Supplemental || binding.DocumentID != op.DocumentID || binding.NodeID != op.NodeID || binding.Round != 1 || binding.DispatchEpoch != 1 {
			t.Fatalf("real squad member lost normal work authority: %+v %v", binding, err)
		}
		dbfx.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", task.ID)
		delivery := withURLParam(newRequest("PATCH", "/api/issues/"+uuidToString(op.IssueID), map[string]any{"status": "in_review"}), "id", uuidToString(op.IssueID))
		delivery.Header.Set("X-Actor-Source", "task_token")
		delivery.Header.Set("X-Agent-ID", worker)
		delivery.Header.Set("X-Task-ID", taskID)
		testutil.Call(t, testHandler.UpdateIssue, delivery).Want(200)
	}
	if children := dbfx.Count(t, "SELECT count(*) FROM issue WHERE parent_issue_id=$1", op.IssueID); children != 0 {
		t.Fatalf("same-Issue collaboration created %d child tasks", children)
	}
	// Membership, rather than the optional mention squad field, is the proof.
	// A forged explicit unrelated squad ID must not acquire formal execution.
	otherSquad := dbfx.Squad(t, "Unrelated squad", uuidToString(leader.ID))
	sourceTask, err := q.GetAgentTask(ctx, parseUUID(source))
	if err != nil {
		t.Fatal(err)
	}
	sourceTask.AgentID = parseUUID(frontend)
	sourceTask.SquadID = parseUUID(otherSquad)
	if err := workflows.GuardManagedTaskClaim(ctx, q, sourceTask); err == nil {
		t.Fatal("unrelated squad provenance was accepted as formal work")
	}
}
