package workflows

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func acceptedSupplementFixture(t *testing.T) managedGuardFixture {
	t.Helper()
	f := setupManagedGuard(t)
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", f.issue)
	f.node.State = NodeAccepted
	f.node.AcceptedIssueRevision = 7
	if err := putNode(context.Background(), f.q, f.node); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f managedGuardFixture) supplement(t *testing.T, ctx context.Context, issue, agent pgtype.UUID, comment string) db.AgentTaskQueue {
	t.Helper()
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	task, err := CreateManagedAgentTask(ctx, f.q.WithTx(tx), db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: agent, RuntimeID: f.runtime, IssueID: issue, TriggerCommentID: uid(comment), OriginatorUserID: uid(f.user), AccountableUserID: uid(f.user)})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestAcceptedSupplementKeepsAcceptanceThroughClaimReportAndFailure(t *testing.T) {
	for _, state := range []string{ExecutionActive, ExecutionPaused, ExecutionCompleted} {
		t.Run(state, func(t *testing.T) {
			f := acceptedSupplementFixture(t)
			ctx := context.Background()
			f.Exec(t, "UPDATE seeyon_workflow_execution SET state=$2 WHERE document_id=$1", f.document, state)
			comment := f.Comment(t, str(f.issue), "Explain the design and add the missing detail")
			task := f.supplement(t, ctx, f.issue, f.agent, comment)
			run, err := f.q.SeeyonGetWorkflowRun(ctx, task.ID)
			if err != nil || !run.Supplemental || run.Round != 1 || run.DispatchEpoch != 1 {
				t.Fatalf("supplement binding: %+v %v", run, err)
			}
			if err := GuardManagedTaskClaim(ctx, f.q, task); err != nil {
				t.Fatal(err)
			}
			if err := GuardManagedTaskReport(ctx, f.q, task); err != nil {
				t.Fatal(err)
			}
			f.Exec(t, "UPDATE agent_task_queue SET status='failed' WHERE id=$1", task.ID)
			current, err := f.q.GetIssue(ctx, f.issue)
			if err != nil {
				t.Fatal(err)
			}
			delivered, err := UpdateDerivedIssueStatus(ctx, f.q, db.UpdateIssueStatusParams{ID: f.issue, WorkspaceID: uid(f.ws), Status: "todo", SourceTaskID: task.ID})
			if err != nil || delivered.Status != "done" || delivered.Revision != current.Revision {
				t.Fatalf("supplement recovery reopened acceptance: %+v %v", delivered, err)
			}
			guardCode(t, GuardManagedIssueUpdate(ctx, f.q, current, db.UpdateIssueParams{ID: f.issue, Status: pgtype.Text{String: "in_progress", Valid: true}, AssigneeType: current.AssigneeType, AssigneeID: current.AssigneeID, ProjectID: current.ProjectID, ParentIssueID: current.ParentIssueID, SourceTaskID: task.ID}), "workflow_transition_requires_coordination")
			n, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work"})
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(n)
			nodes := []db.SeeyonWorkflowNode{n}
			g, _ := DecodeGraph(mustWorkflow(t, f.q, f.ws, f.document).Graph)
			if _, err := refreshExecutionNodes(ctx, f.q, g, nodes); err != nil {
				t.Fatal(err)
			}
			after, _ := json.Marshal(nodes[0])
			if string(after) != string(raw) {
				t.Fatalf("supplement rewrote accepted round: %s -> %s", raw, after)
			}
		})
	}
}

func mustWorkflow(t *testing.T, q *db.Queries, ws string, doc pgtype.UUID) db.SeeyonWorkflowDocument {
	t.Helper()
	d, err := q.SeeyonGetWorkflow(context.Background(), db.SeeyonGetWorkflowParams{WorkspaceID: uid(ws), ID: doc})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestAcceptedSupplementRetryAndReworkFences(t *testing.T) {
	f := acceptedSupplementFixture(t)
	ctx := context.Background()
	comment := f.Comment(t, str(f.issue), "Supplement the implementation")
	task := f.supplement(t, ctx, f.issue, f.agent, comment)
	f.Exec(t, "UPDATE agent_task_queue SET status='failed' WHERE id=$1", task.ID)
	retryID := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime)})
	retry, err := f.q.GetAgentTask(ctx, uid(retryID))
	if err != nil {
		t.Fatal(err)
	}
	if err := BindManagedRetry(ctx, f.q, task, retry); err != nil {
		t.Fatal(err)
	}
	if err := GuardManagedTaskClaim(ctx, f.q, retry); err != nil {
		t.Fatal(err)
	}
	f.node.Round++
	f.node.DispatchEpoch++
	f.node.State = NodeWaiting
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardManagedTaskClaim(ctx, f.q, retry), "workflow_stale_round")
	guardCode(t, GuardManagedTaskReport(ctx, f.q, task), "workflow_stale_round")
}

func TestAcceptedSupplementDoesNotBlockDownstreamButStillBlocksRework(t *testing.T) {
	f := acceptedSupplementFixture(t)
	ctx := context.Background()
	comment := f.Comment(t, str(f.issue), "Additional explanation")
	task := f.supplement(t, ctx, f.issue, f.agent, comment)
	f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", task.ID)
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	nextID := f.Issue(t, "Downstream", testutil.Cols{"parent_issue_id": str(issue.ParentIssueID), "project_id": str(issue.ProjectID), "assignee_type": "agent", "assignee_id": str(f.agent)})
	g := Graph{Nodes: []Node{{ID: "work", Title: "Work", Description: "Deliver the assigned change", Assignee: &Assignee{Type: "agent", ID: str(f.agent)}, IssueID: str(f.issue)}, {ID: "next", Title: "Next", Assignee: &Assignee{Type: "agent", ID: str(f.agent)}, IssueID: nextID}}, Edges: []Edge{{ID: "dependency", Source: "work", Target: "next", Kind: "dependency"}}}
	next := db.SeeyonWorkflowNodeForIssueRow{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "next", Round: 1, DispatchEpoch: 1}
	if err := validateManagedDependencies(ctx, f.q, g, []db.SeeyonWorkflowNode{f.node}, next); err != nil {
		t.Fatalf("supplement blocked accepted dependency: %v", err)
	}
	o := Orchestrator{Q: f.q, TX: f.Pool}
	_, err = o.Rework(ctx, uid(f.ws), f.document, uid(f.user), 1, "work", "Replace the accepted design")
	guardCode(t, err, "workflow_execution_unsettled")
}

func TestAcceptedSupplementCannotActivateWaitingNodesOrConvertOrdinaryRuns(t *testing.T) {
	for _, state := range []string{NodeWaiting, NodeReady, NodeBlocked} {
		t.Run(state, func(t *testing.T) {
			f := acceptedSupplementFixture(t)
			ctx := context.Background()
			f.node.State = state
			if err := putNode(ctx, f.q, f.node); err != nil {
				t.Fatal(err)
			}
			comment := f.Comment(t, str(f.issue), "Please continue")
			_, err := CreateManagedAgentTask(ctx, f.q, db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: f.agent, RuntimeID: f.runtime, IssueID: f.issue, TriggerCommentID: uid(comment)})
			guardCode(t, err, "workflow_transition_requires_coordination")
		})
	}
	f := acceptedSupplementFixture(t)
	ctx := context.Background()
	id := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime)})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(id), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	task, err := f.q.GetAgentTask(ctx, uid(id))
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardManagedTaskClaim(ctx, f.q, task), "workflow_node_not_runnable")
}

func TestAcceptedSupplementCanDelegateWithoutReopeningTheNode(t *testing.T) {
	f := acceptedSupplementFixture(t)
	ctx := context.Background()
	comment := f.Comment(t, str(f.issue), "Add focused validation with a teammate")
	task := f.supplement(t, ctx, f.issue, f.agent, comment)
	source := WithTaskSelection(ctx, str(task.ID))
	if _, _, err := ExistingManagedIssue(source, f.q, uid(f.ws), f.issue, task.ID, "", "agent"); err != nil {
		t.Fatalf("supplemental delegation refused: %v", err)
	}
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	childID := f.Issue(t, "Supplemental validation", testutil.Cols{"parent_issue_id": str(f.issue), "project_id": str(issue.ProjectID), "assignee_type": "agent", "assignee_id": str(f.agent)})
	childTask := f.supplement(t, source, uid(childID), f.agent, "")
	if err := GuardManagedTaskClaim(ctx, f.q, childTask); err != nil {
		t.Fatalf("delegated supplement not claimable: %v", err)
	}
	child, err := f.q.GetIssue(ctx, uid(childID))
	if err != nil {
		t.Fatal(err)
	}
	p := db.UpdateIssueParams{ID: child.ID, Status: pgtype.Text{String: "in_review", Valid: true}, ProjectID: child.ProjectID, ParentIssueID: child.ParentIssueID, AssigneeType: child.AssigneeType, AssigneeID: child.AssigneeID, SourceTaskID: childTask.ID}
	if err := GuardManagedIssueUpdate(ctx, f.q, child, p); err != nil {
		t.Fatalf("supplemental child delivery blocked: %v", err)
	}
	// A pre-acceptance run cannot acquire supplemental delegation authority.
	old := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime)})
	if _, _, err := ExistingManagedIssue(ctx, f.q, uid(f.ws), f.issue, uid(old), "", "agent"); err == nil {
		t.Fatal("ordinary run acquired supplemental child creation authority")
	}
}

func TestAcceptedSupplementRechecksDelegatingRunAfterNodeLock(t *testing.T) {
	for _, change := range []string{"round", "dispatch"} {
		t.Run(change, func(t *testing.T) {
			f := acceptedSupplementFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			first := f.Comment(t, str(f.issue), "Original supplemental work")
			source := f.supplement(t, ctx, f.issue, f.agent, first)
			f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", source.ID)
			next := f.Comment(t, str(f.issue), "Delegated additional work")
			holder, err := f.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback(context.Background())
			newRound := int32(1)
			want := "workflow_stale_dispatch"
			if change == "round" {
				newRound, want = 2, "workflow_stale_round"
			}
			if _, err := holder.Exec(ctx, "UPDATE seeyon_workflow_node SET round=$2,dispatch_epoch=2 WHERE document_id=$1", f.document, newRound); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				tx, err := f.Pool.Begin(ctx)
				if err != nil {
					result <- err
					return
				}
				defer tx.Rollback(context.Background())
				_, err = CreateManagedAgentTask(WithTaskSelection(ctx, str(source.ID)), f.q.WithTx(tx), db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: f.agent, RuntimeID: f.runtime, IssueID: f.issue, TriggerCommentID: uid(next), OriginatorUserID: uid(f.user), AccountableUserID: uid(f.user)})
				if err == nil {
					err = tx.Commit(ctx)
				}
				result <- err
			}()
			// Creation's preflight sees the old committed grant. It must wait on
			// our node row, then reject that grant using the new locked facts.
			for {
				var blocked bool
				if err := f.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1::integer=ANY(pg_blocking_pids(pid)))", int32(holder.Conn().PgConn().PID())).Scan(&blocked); err != nil {
					t.Fatal(err)
				}
				if blocked {
					break
				}
				select {
				case err := <-result:
					t.Fatalf("creation did not wait for the node fence: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(5 * time.Millisecond):
				}
			}
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			guardCode(t, <-result, want)
			if count := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE trigger_comment_id=$1", next); count != 0 {
				t.Fatalf("stale source created %d tasks", count)
			}
		})
	}
}

func TestAcceptedSupplementCarriesFreshTeamDiscussionWithoutChangingOldSnapshot(t *testing.T) {
	f := acceptedSupplementFixture(t)
	ctx := context.Background()
	first := f.Comment(t, str(f.issue), "Use branch feature/supplement and keep the API compatible")
	task := f.supplement(t, ctx, f.issue, f.agent, first)
	before, err := TaskContext(ctx, f.q, task)
	if err != nil || !strings.Contains(before, "feature/supplement") || !strings.Contains(before, "<workflow_supplemental_work>") {
		t.Fatalf("missing supplemental context: %s %v", before, err)
	}
	second := f.Comment(t, str(f.issue), "New team decision: include mobile validation")
	again, err := TaskContext(ctx, f.q, task)
	if err != nil || again != before {
		t.Fatal("existing task snapshot changed")
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task.ID)
	next := f.supplement(t, ctx, f.issue, f.agent, second)
	latest, err := TaskContext(ctx, f.q, next)
	if err != nil || !strings.Contains(latest, "include mobile validation") || !strings.Contains(latest, "feature/supplement") {
		t.Fatalf("new task lost team updates: %s %v", latest, err)
	}
	foreign := f.Workspace(t, "Unrelated", "unrelated-"+str(dbid.NewV7()))
	other := f.Issue(t, "Foreign task", testutil.Cols{"workspace_id": foreign})
	f.Comment(t, other, "PRIVATE_FOREIGN_SUPPLEMENT", testutil.Cols{"workspace_id": foreign})
	discussion, err := recentWorkflowDiscussion(ctx, f.q, mustWorkflow(t, f.q, f.ws, f.document), Graph{Nodes: []Node{{IssueID: other}}})
	if err != nil || strings.Contains(discussion, "PRIVATE_FOREIGN_SUPPLEMENT") {
		t.Fatal("foreign discussion leaked")
	}
}

func TestReferenceOnlyWorkflowDoesNotAdoptManagedTeamDiscussion(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	f.Exec(t, "DELETE FROM seeyon_workflow_execution WHERE document_id=$1", f.document)
	f.Exec(t, "UPDATE seeyon_workflow_document SET orchestration_required=false WHERE id=$1", f.document)
	f.Comment(t, str(f.issue), "MANAGED_ONLY_DISCUSSION_MUST_NOT_BE_INJECTED")
	id := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "originator_user_id": f.user, "accountable_user_id": f.user})
	task, err := f.q.GetAgentTask(ctx, uid(id))
	if err != nil {
		t.Fatal(err)
	}
	text, err := TaskContext(ctx, f.q, task)
	if err != nil || !strings.Contains(text, "Managed plan") {
		t.Fatalf("reference context lost: %q %v", text, err)
	}
	if strings.Contains(text, "<workflow_recent_discussion>") || strings.Contains(text, "MANAGED_ONLY_DISCUSSION_MUST_NOT_BE_INJECTED") || strings.Contains(text, "<workflow_supplemental_work>") {
		t.Fatalf("reference-only task adopted managed context: %q", text)
	}
}
