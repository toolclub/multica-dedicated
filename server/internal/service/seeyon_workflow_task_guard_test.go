package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSeeyonWorkflowOldTerminalCallbacksDoNotChangeNewRound(t *testing.T) {
	f, _ := newPrincipalFixture(t)
	ctx := context.Background()
	ws, user := parseTestUUID(t, f.WorkspaceID), parseTestUUID(t, f.UserID)
	project := f.Project(t, "Workflow project")
	parent := f.Issue(t, "Workflow parent", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "Qoder runtime", testutil.Cols{"provider": "qoder_cloud", "runtime_mode": "cloud"})
	agent := f.Agent(t, "Qoder worker", runtime)
	issueID := f.Issue(t, "New round underway", testutil.Cols{"parent_issue_id": parent, "project_id": project, "status": "in_progress", "assignee_type": "agent", "assignee_id": agent})
	issue, err := f.q.GetIssue(ctx, parseTestUUID(t, issueID))
	if err != nil {
		t.Fatal(err)
	}
	g := workflows.Graph{Nodes: []workflows.Node{{ID: "work", Title: "Work", Description: "Deliver change", Assignee: &workflows.Assignee{Type: "agent", ID: agent}, IssueID: issueID}}, Edges: []workflows.Edge{}}
	raw, _ := json.Marshal(g)
	docID := f.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": f.WorkspaceID, "kind": "reference", "owner_id": f.UserID, "name": "Plan", "graph": raw, "issue_id": parent, "project_id": project, "active_revision": 1})
	doc := parseTestUUID(t, docID)
	_, err = f.q.SeeyonCreateWorkflowRevision(ctx, db.SeeyonCreateWorkflowRevisionParams{DocumentID: doc, Revision: 1, Name: "Plan", Graph: raw, Text: "Plan", CreatedBy: user})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.q.SeeyonCreateWorkflowExecution(ctx, db.SeeyonCreateWorkflowExecutionParams{State: workflows.ExecutionActive, WorkspaceID: ws, DocumentID: doc, PlanHash: workflows.SemanticPlanHash(parseTestUUID(t, project), g), Graph: raw, ConfirmedBy: user})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.q.SeeyonPutWorkflowExecutionNode(ctx, db.SeeyonPutWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "work", Round: 2, DispatchEpoch: 2, IssueID: issue.ID, State: "running", InputRounds: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{"qoder_issue_revision": issue.Revision})
	taskID := f.Task(t, agent, testutil.Cols{"issue_id": issueID, "runtime_id": runtime, "status": "cancelled", "context": marker})
	task, err := f.q.GetAgentTask(ctx, parseTestUUID(t, taskID))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: task.ID, WorkspaceID: ws, DocumentID: doc, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_run", "seeyon_workflow_node", "seeyon_workflow_execution", "seeyon_workflow_revision"} {
			_, _ = f.Pool.Exec(context.Background(), "DELETE FROM "+table+" WHERE document_id=$1", doc)
		}
	})

	// The terminal CAS returns the old cancelled task; no completion side
	// effect is allowed to re-open that result or touch the new round.
	completed, transitioned, err := f.svc.TaskSvc.CompleteTaskWithTransition(ctx, task.ID, []byte(`{"output":"late completion"}`), "", "", "", false, "", "")
	if err != nil || transitioned || completed.Status != "cancelled" {
		t.Fatalf("late completion: %+v %t %v", completed, transitioned, err)
	}

	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	change, err := syncQoderIssue(ctx, f.q.WithTx(tx), task, true)
	if err != nil || change != nil {
		t.Fatalf("stale Qoder status propagation: %+v %v", change, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	_, err = f.svc.TaskSvc.updateWorkflowDerivedIssueStatus(ctx, db.UpdateIssueStatusParams{ID: issue.ID, WorkspaceID: ws, Status: "todo", SourceTaskID: task.ID})
	var refusal *workflows.Failure
	if !errors.As(err, &refusal) || refusal.ErrorCode != "workflow_stale_round" {
		t.Fatalf("late recovery: %v", err)
	}
	current, err := f.q.GetIssue(ctx, issue.ID)
	if err != nil || current.Status != "in_progress" || current.Revision != issue.Revision {
		t.Fatalf("new round changed: %+v %v", current, err)
	}

	// Final delivery treats a stale queued run as a terminal refusal, instead
	// of sending it around the infrastructure requeue loop indefinitely.
	_, err = f.svc.TaskSvc.FinalizeTaskClaim(ctx, task, db.CreateTaskTokenParams{}, CommentDeliveryReceipt{}, false, nil, nil)
	var delivery *ClaimDeliveryAuthzError
	if !errors.As(err, &delivery) || delivery.Reason != "workflow_stale_round" {
		t.Fatalf("claim refusal: %v", err)
	}
}
