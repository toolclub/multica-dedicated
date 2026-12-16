package handler

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestWorkflowAcceptedIssueCommentsStillDispatchAndRetainAcceptance(t *testing.T) {
	op, agent := managedWakeupFixture(t, false)
	setCompactWorkflowClaimScope(t, op)
	ctx := context.Background()
	dbfx.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", op.IssueID)
	dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='accepted',accepted_issue_revision=7 WHERE document_id=$1", op.DocumentID)
	for _, mention := range []bool{false, true} {
		t.Run(fmt.Sprint("mention=", mention), func(t *testing.T) {
			content := "Explain the design and implement the additional detail"
			if mention {
				content = "[@Worker](mention://agent/" + uuidToString(agent.ID) + ") " + content
			}
			var response struct {
				ID string `json:"id"`
			}
			req := withURLParam(newRequest("POST", "/api/issues/"+uuidToString(op.IssueID)+"/comments", map[string]any{"content": content}), "id", uuidToString(op.IssueID))
			testutil.Call(t, testHandler.CreateComment, req).Want(201).JSON(&response)
			var taskID string
			if err := testPool.QueryRow(ctx, "SELECT id::text FROM agent_task_queue WHERE issue_id=$1 AND trigger_comment_id=$2", op.IssueID, response.ID).Scan(&taskID); err != nil {
				t.Fatalf("saved comment did not dispatch: %v", err)
			}
			task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
			if err != nil {
				t.Fatal(err)
			}
			claimed := claimCompactWorkflowFollowup(t, task)
			if !strings.Contains(claimed.TriggerCommentContent, content) ||
				!strings.Contains(claimed.TriggerCommentContent, "<workflow_delivery_handoff>") || !strings.Contains(claimed.TriggerCommentContent, compactFollowupScope) {
				t.Fatalf("comment wakeup lost the comment or confirmed scope: %q", claimed.TriggerCommentContent)
			}
			run, err := testHandler.Queries.SeeyonGetWorkflowRun(ctx, task.ID)
			if err != nil || !run.Supplemental {
				t.Fatalf("missing supplemental binding: %+v %v", run, err)
			}
			if _, err := testHandler.TaskService.StartTask(ctx, task.ID); err != nil {
				t.Fatal(err)
			}
			if completed, transitioned, err := testHandler.TaskService.CompleteTaskWithTransition(ctx, task.ID, []byte(`{"output":"Additional design detail delivered"}`), "", "", "", false, "", ""); err != nil || !transitioned || completed.Status != "completed" {
				t.Fatalf("supplement completion did not settle: %s %t %v", completed.Status, transitioned, err)
			}
			issue, err := testHandler.Queries.GetIssue(ctx, op.IssueID)
			if err != nil || issue.Status != "done" {
				t.Fatalf("accepted Issue changed: %s %v", issue.Status, err)
			}
			n, err := testHandler.Queries.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID})
			if err != nil || n.State != workflows.NodeAccepted || n.Round != 1 || n.DispatchEpoch != 1 || n.AcceptedIssueRevision != 7 {
				t.Fatalf("accepted node changed: %+v %v", n, err)
			}
		})
	}
}
