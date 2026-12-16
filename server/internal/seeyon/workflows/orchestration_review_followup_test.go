package workflows

import (
	"context"

	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestMemberApprovalReplyAcceptsUnchangedDeliveryWithoutSecondReview(t *testing.T) {
	for _, scenario := range []string{"unchanged", "prior discussion", "own progress reply", "deleted attachment", "old version", "another worker", "edited issue", "new attachment", "withdrawn approval", "parent instructions changed"} {
		t.Run(scenario, func(t *testing.T) {
			f := setupManagedGuard(t)
			ctx := context.Background()
			configureCollaborationNode(t, f, Assignee{Type: "agent", ID: str(f.agent)}, NodeReview, "in_review")
			primary := uid(f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "workspace_id": f.ws, "runtime_id": str(f.runtime), "status": "completed"}))
			f.Exec(t, "UPDATE agent_task_queue SET completed_at=now() WHERE id=$1", primary)
			f.Exec(t, "UPDATE seeyon_workflow_node SET run_id=$1 WHERE document_id=$2", primary, f.document)
			if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: primary, WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
				t.Fatal(err)
			}
			executor := &workflowTestExecutor{f: f.apiFixture, calls: map[string]int{}}
			o := Orchestrator{Q: f.q, TX: f.Pool, Executor: executor}
			s, err := o.Reconcile(ctx, uid(f.ws), f.document)
			s = mustStatus(t, s, err)
			if len(executor.calls) != 1 {
				t.Fatalf("expected initial review notice: %v", executor.calls)
			}
			if scenario == "prior discussion" {
				f.Comment(t, str(f.issue), "先问一下目前进度")
				f.Exec(t, "UPDATE issue SET revision=revision+1,updated_at=now() WHERE id=$1", f.issue)
			}
			comment := f.Comment(t, str(f.issue), "这版我看过了，放行并继续")
			task := f.supplement(t, ctx, f.issue, f.agent, comment)
			f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", task.ID)
			s, err = o.Reconcile(ctx, uid(f.ws), f.document)
			s = mustStatus(t, s, err)
			if err := describeReviewFollowup(ctx, f.q, uid(f.ws), f.document, task.ID, &s); err != nil {
				t.Fatal(err)
			}
			if !containsString(nodeState(t, s, "work").AllowedActions, OperationAccept) {
				t.Fatalf("reply did not see its authorized action: %+v", s)
			}
			ctx = WithOperationActor(ctx, "agent", f.agent, task.ID)
			issue, err := f.q.GetIssue(ctx, f.issue)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "own progress reply":
				f.Comment(t, str(f.issue), "已收到，正在登记这版验收", testutil.Cols{"author_type": "agent", "author_id": str(f.agent), "source_task_id": str(task.ID), "parent_id": comment})
				f.Exec(t, "UPDATE issue SET revision=revision+1,updated_at=now() WHERE id=$1", f.issue)
			case "deleted attachment":
				// The native attachment delete increments revision without changing updated_at.
				f.Exec(t, "UPDATE issue SET revision=revision+1 WHERE id=$1", f.issue)
			case "old version":
				f.Exec(t, "UPDATE seeyon_workflow_execution SET version=version+1 WHERE document_id=$1", f.document)
			case "edited issue":
				f.Exec(t, "UPDATE issue SET description='new delivery',updated_at=now(),revision=revision+1 WHERE id=$1", f.issue)
			case "new attachment":
				f.Insert(t, "attachment", testutil.Cols{"workspace_id": f.ws, "issue_id": str(f.issue), "uploader_type": "member", "uploader_id": f.user, "filename": "new-evidence.md", "url": "/new-evidence", "size_bytes": 32, "content_type": "text/markdown"})
			case "parent instructions changed":
				child, err := f.q.GetIssue(ctx, f.issue)
				if err != nil {
					t.Fatal(err)
				}
				f.Comment(t, str(child.ParentIssueID), "刚发现附件有错，先别放行。")
			case "withdrawn approval":
				f.Exec(t, "UPDATE comment SET content='先别放行',revision=revision+1,updated_at=now() WHERE id=$1", comment)
			case "another worker":
				f.Task(t, str(f.agent), testutil.Cols{"workspace_id": f.ws, "issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "running"})
			}
			issue, err = f.q.GetIssue(ctx, f.issue)
			if err != nil {
				t.Fatal(err)
			}
			s, err = o.Accept(ctx, uid(f.ws), f.document, uid(f.user), s.Version, "work", 1, issue.Revision)
			if scenario != "unchanged" && scenario != "prior discussion" && scenario != "own progress reply" && scenario != "old version" {
				guardCode(t, err, "workflow_acceptance_stale")
				binding, err := f.q.SeeyonGetWorkflowRun(ctx, task.ID)
				if err != nil || binding.Supplemental {
					t.Fatalf("rejected acceptance changed the worker binding: %v %v", binding, err)
				}
				return
			}
			s = mustStatus(t, s, err)
			if nodeState(t, s, "work").State != NodeAccepted || s.State != ExecutionCompleted {
				t.Fatalf("did not advance the approved delivery: %+v", s)
			}
			binding, err := f.q.SeeyonGetWorkflowRun(ctx, task.ID)
			if err != nil || !binding.Supplemental {
				t.Fatalf("approval reply still owns delivery: %v %v", binding, err)
			}
			if f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='accept' AND state='completed'", f.document) != 1 {
				t.Fatal("missing native acceptance")
			}
			if len(executor.calls) != 2 {
				t.Fatalf("expected original notification and one native acceptance: %v", executor.calls)
			}
		})
	}
}
