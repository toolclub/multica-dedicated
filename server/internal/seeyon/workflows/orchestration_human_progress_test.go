package workflows

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestHumanWorkflowStartUsesInProgress(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	configureCollaborationNode(t, f, Assignee{Type: "member", ID: f.user}, NodeReady, "backlog")
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	op := WorkflowOperation{Kind: OperationStart, WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: f.node.DispatchEpoch, IssueID: f.issue, ProjectID: uid(f.project), IssueRevision: issue.Revision, Node: Node{ID: "work", Title: "Human review", Assignee: &Assignee{Type: "member", ID: f.user}}}
	calls := 0
	_, err = ExecuteNativeIssueOperation(ctx, f.q, op, func(_ context.Context, _ WorkflowOperation, method, id string, body any, action string) (json.RawMessage, error) {
		calls++
		patch := body.(map[string]any)
		if method != http.MethodPatch || action != "update" || patch["status"] != "in_progress" || patch["suppress_run"] != true {
			t.Fatalf("wrong human dispatch: %s %s %+v", method, action, body)
		}
		return json.RawMessage(`{}`), nil
	})
	if err != nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestHumanWorkflowAcceptWithoutReviewStatus(t *testing.T) {
	for _, status := range []string{"todo", "in_progress"} {
		t.Run(status, func(t *testing.T) {
			f := setupNodeAcceptance(t)
			ctx := context.Background()
			issue, err := f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: uid(f.ws), ID: uid(f.graph.Nodes[0].IssueID), Status: status})
			if err != nil {
				t.Fatal(err)
			}
			n, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: uid(f.ws), DocumentID: uid(f.document), NodeID: "a"})
			if err != nil {
				t.Fatal(err)
			}
			n.State = NodeRunning
			n.Reason = "workflow_waiting_for_issue_update"
			if err = putNode(ctx, f.q, n); err != nil {
				t.Fatal(err)
			}
			before, err := f.orchestrator.Status(ctx, uid(f.ws), uid(f.document))
			before = mustStatus(t, before, err)
			if !containsString(nodeState(t, before, "a").AllowedActions, OperationAccept) {
				t.Fatal("human node has no acceptance button")
			}
			_, err = f.orchestrator.Accept(ctx, uid(f.ws), uid(f.document), uid(f.colleague), before.Version, "a", n.Round, issue.Revision)
			if err != nil {
				t.Fatal(err)
			}
			for range 3 {
				_, err = f.orchestrator.Reconcile(ctx, uid(f.ws), uid(f.document))
				if err != nil {
					t.Fatal(err)
				}
			}
			after, err := f.orchestrator.Status(ctx, uid(f.ws), uid(f.document))
			after = mustStatus(t, after, err)
			if nodeState(t, after, "a").State != NodeAccepted || nodeState(t, after, "b").State != NodeRunning {
				t.Fatalf("human approval did not advance: %+v", after.Nodes)
			}
		})
	}
}

func TestMikaCanUpdateHumanNodeFromParentOrChild(t *testing.T) {
	for _, source := range []string{"member", "mika-child", "mika-parent"} {
		t.Run(source, func(t *testing.T) {
			f := setupManagedGuard(t)
			ctx := context.Background()
			configureCollaborationNode(t, f, Assignee{Type: "member", ID: f.user}, NodeRunning, "todo")
			var sourceID pgtype.UUID
			if source != "member" {
				mika := f.Agent(t, "Mika", str(f.runtime), testutil.Cols{"system_key": "mika"})
				issue, _ := f.q.GetIssue(ctx, f.issue)
				target := f.issue
				if source == "mika-parent" {
					target = issue.ParentIssueID
				}
				task := f.Task(t, mika, testutil.Cols{"runtime_id": str(f.runtime), "issue_id": str(target), "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
				sourceID = uid(task)
				if source == "mika-child" {
					if err := f.q.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: sourceID, WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
						t.Fatal(err)
					}
				}
				f.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{"task_id": task, "workspace_id": f.ws, "document_id": str(f.document), "revision": 1, "text": "Current workflow"}, "task_id=$1", task)
			}
			if source != "member" {
				waiting := f.node
				waiting.State = NodeWaiting
				waiting.Reason = "workflow_waiting_for_predecessor"
				if err := putNode(ctx, f.q, waiting); err != nil {
					t.Fatal(err)
				}
				current, err := f.q.GetIssue(ctx, f.issue)
				if err != nil {
					t.Fatal(err)
				}
				p := db.UpdateIssueParams{ID: f.issue, Status: pgtype.Text{String: "blocked", Valid: true}, AssigneeType: current.AssigneeType, AssigneeID: current.AssigneeID, ProjectID: current.ProjectID, ParentIssueID: current.ParentIssueID, SourceTaskID: sourceID}
				if err = GuardManagedIssueUpdate(ctx, f.q, current, p); err != nil {
					t.Fatalf("%s could not report a blocker before dispatch: %v", source, err)
				}
				p.Status.String = "done"
				if err = GuardManagedIssueUpdate(ctx, f.q, current, p); err != nil {
					t.Fatalf("%s could not complete a waiting node: %v", source, err)
				}
				running := f.node
				running.State = NodeRunning
				if err := putNode(ctx, f.q, running); err != nil {
					t.Fatal(err)
				}
			}
			for _, status := range []string{"in_progress", "in_review", "done"} {
				current, err := f.q.GetIssue(ctx, f.issue)
				if err != nil {
					t.Fatal(err)
				}
				p := db.UpdateIssueParams{ID: f.issue, Status: pgtype.Text{String: status, Valid: true}, AssigneeType: current.AssigneeType, AssigneeID: current.AssigneeID, ProjectID: current.ProjectID, ParentIssueID: current.ParentIssueID, SourceTaskID: sourceID}
				if err = GuardManagedIssueUpdate(ctx, f.q, current, p); err != nil {
					t.Fatalf("%s -> %s: %v", source, status, err)
				}
				updated, err := f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: uid(f.ws), ID: f.issue, Status: status})
				if err != nil {
					t.Fatal(err)
				}
				if err = RecordManagedIssueUpdate(ctx, f.q, updated, sourceID, true); err != nil {
					t.Fatal(err)
				}
			}
			node, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work"})
			if err != nil {
				t.Fatal(err)
			}
			if node.State != NodeAccepted || node.Round != 1 || node.IssueID != f.issue || node.AcceptedIssueRevision == 0 {
				t.Fatalf("completion receipt missing: %+v", node)
			}
		})
	}
}
