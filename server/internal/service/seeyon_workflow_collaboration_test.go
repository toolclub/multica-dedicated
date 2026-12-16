package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type qoderCollaborationFixture struct {
	principalFixture
	document, rootIssue, issue, task string
}

func setupQoderCollaboration(t *testing.T, depth int, completing bool) qoderCollaborationFixture {
	t.Helper()
	f, _ := newPrincipalFixture(t)
	ctx := context.Background()
	ws, user := parseTestUUID(t, f.WorkspaceID), parseTestUUID(t, f.UserID)
	project := f.Project(t, "Collaboration lifecycle project")
	parent := f.Issue(t, "Collaboration parent", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "Qoder collaboration runtime", testutil.Cols{"provider": "qoder_cloud", "runtime_mode": "cloud"})
	agent := f.Agent(t, "Qoder collaborator", runtime)
	status, nodeState := "todo", workflows.NodeRunning
	if completing {
		status = "in_progress"
	}
	if depth > 0 {
		status, nodeState = "done", workflows.NodeAccepted
	}
	rootIssue := f.Issue(t, "Planned node", testutil.Cols{"parent_issue_id": parent, "project_id": project, "assignee_type": "agent", "assignee_id": agent, "status": status})
	issue := rootIssue
	for level := 0; level < depth; level++ {
		issue = f.Issue(t, fmt.Sprintf("Delegated supplement %d", level), testutil.Cols{"parent_issue_id": issue, "project_id": project, "assignee_type": "agent", "assignee_id": agent, "status": "todo"})
	}
	g := workflows.Graph{Nodes: []workflows.Node{{ID: "work", Title: "Planned node", Description: "Retain the planned delivery state", IssueID: rootIssue, Assignee: &workflows.Assignee{Type: "agent", ID: agent}}}, Edges: []workflows.Edge{}}
	raw, _ := json.Marshal(g)
	document := f.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": f.WorkspaceID, "owner_id": f.UserID, "kind": "reference", "name": "Supplement lifecycle plan", "graph": raw, "issue_id": parent, "project_id": project, "active_revision": 1})
	doc := parseTestUUID(t, document)
	if _, err := f.q.SeeyonCreateWorkflowRevision(ctx, db.SeeyonCreateWorkflowRevisionParams{DocumentID: doc, Revision: 1, Name: "Supplement lifecycle plan", Graph: raw, Text: "Plan", CreatedBy: user}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.q.SeeyonCreateWorkflowExecution(ctx, db.SeeyonCreateWorkflowExecutionParams{WorkspaceID: ws, DocumentID: doc, State: workflows.ExecutionActive, PlanHash: workflows.SemanticPlanHash(parseTestUUID(t, project), g), Graph: raw, ConfirmedBy: user}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.q.SeeyonPutWorkflowExecutionNode(ctx, db.SeeyonPutWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "work", Round: 1, DispatchEpoch: 1, IssueID: parseTestUUID(t, rootIssue), State: nodeState, InputRounds: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	current, err := f.q.GetIssue(ctx, parseTestUUID(t, issue))
	if err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(map[string]any{"qoder_issue_revision": current.Revision})
	task := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "status": "running", "context": marker})
	if err := f.q.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: parseTestUUID(t, task), WorkspaceID: ws, DocumentID: doc, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_run", "seeyon_workflow_node", "seeyon_workflow_execution", "seeyon_workflow_revision"} {
			_, _ = f.Pool.Exec(context.Background(), "DELETE FROM "+table+" WHERE document_id=$1", doc)
		}
	})
	return qoderCollaborationFixture{f, document, rootIssue, issue, task}
}

func (f qoderCollaborationFixture) sync(t *testing.T, completing bool) *qoderIssueChange {
	t.Helper()
	ctx := context.Background()
	task, err := f.q.GetAgentTask(ctx, parseTestUUID(t, f.task))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	change, err := syncQoderIssue(ctx, f.q.WithTx(tx), task, completing)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return change
}

func TestQoderSupplementalRootCannotOwnPlannedNodeStatus(t *testing.T) {
	for _, completing := range []bool{false, true} {
		t.Run(fmt.Sprint("completing=", completing), func(t *testing.T) {
			f := setupQoderCollaboration(t, 0, completing)
			ctx := context.Background()
			before, err := f.q.GetIssue(ctx, parseTestUUID(t, f.issue))
			if err != nil {
				t.Fatal(err)
			}
			if change := f.sync(t, completing); change != nil {
				t.Fatalf("supplement took ownership of the planned node: %+v", change)
			}
			after, err := f.q.GetIssue(ctx, before.ID)
			if err != nil || after.Status != before.Status || after.Revision != before.Revision {
				t.Fatalf("supplement changed planned status: %s/%d -> %s/%d %v", before.Status, before.Revision, after.Status, after.Revision, err)
			}
			if count := f.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='status_changed'", f.issue); count != 0 {
				t.Fatalf("supplement created %d false status activities", count)
			}
		})
	}
}

func TestQoderSupplementalDescendantsRetainTheirOwnLifecycle(t *testing.T) {
	for _, depth := range []int{1, 2} {
		t.Run(fmt.Sprint("depth=", depth), func(t *testing.T) {
			f := setupQoderCollaboration(t, depth, false)
			ctx := context.Background()
			start := f.sync(t, false)
			if start == nil || start.issue.Status != "in_progress" {
				t.Fatalf("delegated Issue failed to start: %+v", start)
			}
			finish := f.sync(t, true)
			if finish == nil || finish.issue.Status != "in_review" {
				t.Fatalf("delegated Issue failed to deliver: %+v", finish)
			}
			root, err := f.q.GetIssue(ctx, parseTestUUID(t, f.rootIssue))
			if err != nil || root.Status != "done" {
				t.Fatalf("delegated supplement reopened accepted root: %s %v", root.Status, err)
			}
			node, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: parseTestUUID(t, f.WorkspaceID), DocumentID: parseTestUUID(t, f.document), NodeID: "work"})
			if err != nil || node.State != workflows.NodeAccepted || node.Round != 1 || node.DispatchEpoch != 1 {
				t.Fatalf("delegation changed the workflow node: %+v %v", node, err)
			}
			if count := f.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='status_changed'", f.issue); count != 2 {
				t.Fatalf("delegated Issue lifecycle activities=%d want 2", count)
			}
		})
	}
}
