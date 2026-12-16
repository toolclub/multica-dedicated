package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func configureCollaborationNode(t *testing.T, f managedGuardFixture, assignee Assignee, state, status string) Graph {
	t.Helper()
	f.Exec(t, "UPDATE issue SET assignee_type=$2,assignee_id=$3,status=$4 WHERE id=$1", f.issue, assignee.Type, assignee.ID, status)
	g := Graph{Nodes: []Node{{ID: "work", Title: "Work", Description: "Deliver the assigned change", Assignee: &assignee, IssueID: str(f.issue), RequiresConfirmation: true}}, Edges: []Edge{}}
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", f.document, raw)
	f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1", f.document, raw)
	f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", f.document, raw, SemanticPlanHash(uid(f.project), g))
	n := f.node
	n.State = state
	if err := putNode(context.Background(), f.q, n); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestWorkflowCommentCollaborationDoesNotAcquirePlannedDelivery(t *testing.T) {
	for _, assignment := range []string{"member", "agent", "squad"} {
		for _, state := range []string{NodeWaiting, NodeReady, NodeRunning, NodeReview, NodeAccepted, NodeBlocked} {
			t.Run(assignment+"/"+state, func(t *testing.T) {
				f := setupManagedGuard(t)
				ctx := context.Background()
				assignee := Assignee{Type: assignment, ID: str(f.agent)}
				if assignment == "member" {
					assignee.ID = f.user
				} else if assignment == "squad" {
					assignee.ID = f.Squad(t, "Delivery squad", str(f.agent))
				}
				status := "todo"
				if state == NodeReview {
					status = "in_review"
				} else if state == NodeAccepted {
					status = "done"
				}
				g := configureCollaborationNode(t, f, assignee, state, status)
				other := f.Agent(t, "Collaborating Mika", str(f.runtime))
				comment := f.Comment(t, str(f.issue), "Discuss this node and record the clarification")
				task := f.supplement(t, ctx, f.issue, uid(other), comment)
				run, err := f.q.SeeyonGetWorkflowRun(ctx, task.ID)
				if err != nil || !run.Supplemental || run.Round != f.node.Round || run.DispatchEpoch != f.node.DispatchEpoch {
					t.Fatalf("collaboration binding: %+v %v", run, err)
				}
				if err := GuardManagedTaskClaim(ctx, f.q, task); err != nil {
					t.Fatalf("collaborating Agent could not claim: %v", err)
				}
				if err := GuardManagedTaskReport(ctx, f.q, task); err != nil {
					t.Fatal(err)
				}
				issue, err := f.q.GetIssue(ctx, f.issue)
				if err != nil {
					t.Fatal(err)
				}
				target := "in_progress"
				p := db.UpdateIssueParams{ID: f.issue, SourceTaskID: task.ID, Status: pgtype.Text{String: target, Valid: true}, AssigneeID: issue.AssigneeID, AssigneeType: issue.AssigneeType, ParentIssueID: issue.ParentIssueID, ProjectID: issue.ProjectID}
				guardCode(t, GuardManagedIssueUpdate(ctx, f.q, issue, p), "workflow_transition_requires_coordination")
				p.Status = pgtype.Text{String: "done", Valid: true}
				if status != "done" {
					guardCode(t, GuardManagedIssueUpdate(ctx, f.q, issue, p), "workflow_transition_requires_coordination")
				}
				preserve, err := PreserveSupplementalIssueStatus(ctx, f.q, task)
				if err != nil || !preserve {
					t.Fatalf("native lifecycle acquired node state: %t %v", preserve, err)
				}
				derived, err := UpdateDerivedIssueStatus(ctx, f.q, db.UpdateIssueStatusParams{ID: f.issue, WorkspaceID: uid(f.ws), Status: "todo", SourceTaskID: task.ID})
				if err != nil || derived.Status != status || derived.Revision != issue.Revision {
					t.Fatalf("collaboration rewrote node status: %+v %v", derived, err)
				}
				f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", task.ID)
				nodes, err := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
				if err != nil {
					t.Fatal(err)
				}
				if state != NodeWaiting && state != NodeReady {
					if _, err := refreshExecutionNodes(ctx, f.q, g, nodes); err != nil {
						t.Fatal(err)
					}
				}
				if len(nodes) != 1 || nodes[0].State != state || nodes[0].RunID.Valid || nodes[0].Round != 1 || nodes[0].DispatchEpoch != 1 {
					t.Fatalf("discussion acquired delivery round: %+v", nodes)
				}
			})
		}
	}
}

func TestWorkflowPlannedWorkerFollowupRetainsDeliverySemantics(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	configureCollaborationNode(t, f, Assignee{Type: "agent", ID: str(f.agent)}, NodeRunning, "in_progress")
	comment := f.Comment(t, str(f.issue), "Finish the requested implementation")
	task := f.supplement(t, ctx, f.issue, f.agent, comment)
	run, err := f.q.SeeyonGetWorkflowRun(ctx, task.ID)
	if err != nil || run.Supplemental {
		t.Fatalf("planned follow-up lost delivery authority: %+v %v", run, err)
	}
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	p := db.UpdateIssueParams{ID: f.issue, SourceTaskID: task.ID, Status: pgtype.Text{String: "in_review", Valid: true}, AssigneeID: issue.AssigneeID, AssigneeType: issue.AssigneeType, ParentIssueID: issue.ParentIssueID, ProjectID: issue.ProjectID}
	if err := GuardManagedIssueUpdate(ctx, f.q, issue, p); err != nil {
		t.Fatalf("planned worker cannot submit review: %v", err)
	}
}

func TestWorkflowHumanAcceptanceCanFinishWhileDiscussionContinues(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	configureCollaborationNode(t, f, Assignee{Type: "member", ID: f.user}, NodeReview, "in_review")
	comment := f.Comment(t, str(f.issue), "Discuss the human clarification, without approving it")
	task := f.supplement(t, ctx, f.issue, f.agent, comment)
	f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", task.ID)
	o := &Orchestrator{Q: f.q, TX: f.Pool, Executor: &workflowTestExecutor{f: f.apiFixture, calls: map[string]int{}}}
	s, err := o.Status(ctx, uid(f.ws), f.document)
	s = mustStatus(t, s, err)
	n := nodeState(t, s, "work")
	if n.State != NodeReview || !containsString(n.AllowedActions, OperationAccept) || !containsString(n.AllowedActions, OperationRework) {
		t.Fatalf("discussion hid human acceptance or allowed physical rework: %+v", n)
	}
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	s, err = o.Accept(ctx, uid(f.ws), f.document, uid(f.user), s.Version, "work", 1, issue.Revision)
	s = mustStatus(t, s, err)
	for range 3 {
		s, err = o.Reconcile(ctx, uid(f.ws), f.document)
		s = mustStatus(t, s, err)
	}
	if nodeState(t, s, "work").State != NodeAccepted {
		t.Fatalf("discussion blocked valid human acceptance: %+v", s)
	}
	if err := GuardManagedTaskClaim(ctx, f.q, task); err != nil {
		t.Fatalf("human acceptance revoked ongoing discussion: %v", err)
	}
	_, err = o.Rework(ctx, uid(f.ws), f.document, uid(f.user), s.Version, "work", "Change the accepted baseline")
	guardCode(t, err, "workflow_execution_unsettled")
}

func TestAssignedWorkerHandlingApprovalOnSubmittedIssue(t *testing.T) {
	for _, tc := range []struct {
		status     string
		author     string
		reviewOnly bool
	}{
		{"done", "member", true},
		{"in_review", "member", false},
		{"cancelled", "member", false},
		{"done", "agent", false},
	} {
		t.Run(tc.status+"/"+tc.author, func(t *testing.T) {
			f := setupManagedGuard(t)
			ctx := context.Background()
			configureCollaborationNode(t, f, Assignee{Type: "agent", ID: str(f.agent)}, NodeReview, tc.status)
			authorID := f.user
			if tc.author == "agent" {
				authorID = str(f.agent)
			}
			comment := f.Comment(t, str(f.issue), "这版我验过了，放行并继续", testutil.Cols{"author_type": tc.author, "author_id": authorID})
			task := f.supplement(t, ctx, f.issue, f.agent, comment)
			run, err := f.q.SeeyonGetWorkflowRun(ctx, task.ID)
			if err != nil || run.Supplemental != tc.reviewOnly {
				t.Fatalf("review discussion=%t want %t: %v", run.Supplemental, tc.reviewOnly, err)
			}
			f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", task.ID)
			o := Orchestrator{Q: f.q, TX: f.Pool, Executor: &workflowTestExecutor{f: f.apiFixture, calls: map[string]int{}}}
			s, err := o.Status(ctx, uid(f.ws), f.document)
			s = mustStatus(t, s, err)
			n := nodeState(t, s, "work")
			if containsString(n.AllowedActions, OperationAccept) != tc.reviewOnly {
				t.Fatalf("unexpected actions while reply is running: %+v", n)
			}
			if tc.reviewOnly {
				ctx = WithOperationActor(ctx, "agent", f.agent, task.ID)
				issue, err := f.q.GetIssue(ctx, f.issue)
				if err != nil {
					t.Fatal(err)
				}
				_, err = o.Accept(ctx, uid(f.ws), f.document, uid(f.user), s.Version, n.NodeID, n.Round, issue.Revision)
				if err != nil {
					t.Fatal(err)
				}
				s, err = o.Reconcile(ctx, uid(f.ws), f.document)
				s = mustStatus(t, s, err)
				if nodeState(t, s, "work").State != NodeAccepted {
					t.Fatal("explicit acceptance did not commit")
				}
			}
		})
	}
}

func TestWorkflowCollaborationDelegationRespectsGateAndChildProgress(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	configureCollaborationNode(t, f, Assignee{Type: "member", ID: f.user}, NodeWaiting, "todo")
	comment := f.Comment(t, str(f.issue), "Discuss preparation before the predecessor is released")
	task := f.supplement(t, ctx, f.issue, f.agent, comment)
	source := WithTaskSelection(ctx, str(task.ID))
	_, _, err := ExistingManagedIssue(source, f.q, uid(f.ws), f.issue, task.ID, "", "agent")
	guardCode(t, err, "workflow_node_not_runnable")
	// A native dependency release changes the node state, not the discussion's
	// round. Its later scoped delegation may then own its child Issue progress.
	f.node.State = NodeRunning
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ExistingManagedIssue(source, f.q, uid(f.ws), f.issue, task.ID, "", "agent"); err != nil {
		t.Fatal(err)
	}
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	childID := f.Issue(t, "Collaboration child", testutil.Cols{"parent_issue_id": str(f.issue), "project_id": str(issue.ProjectID), "assignee_type": "agent", "assignee_id": str(f.agent)})
	childTask := f.supplement(t, source, uid(childID), f.agent, "")
	if err := GuardManagedTaskClaim(ctx, f.q, childTask); err != nil {
		t.Fatal(err)
	}
	preserve, err := PreserveSupplementalIssueStatus(ctx, f.q, childTask)
	if err != nil || preserve {
		t.Fatalf("supplemental child lost its own native progress: %t %v", preserve, err)
	}
	child, err := f.q.GetIssue(ctx, uid(childID))
	if err != nil {
		t.Fatal(err)
	}
	p := db.UpdateIssueParams{ID: child.ID, SourceTaskID: childTask.ID, Status: pgtype.Text{String: "in_review", Valid: true}, AssigneeID: child.AssigneeID, AssigneeType: child.AssigneeType, ParentIssueID: child.ParentIssueID, ProjectID: child.ProjectID}
	if err := GuardManagedIssueUpdate(ctx, f.q, child, p); err != nil {
		t.Fatal(err)
	}
	// A later explicit retry/rework still revokes both root and child grants.
	f.node.DispatchEpoch++
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardManagedTaskClaim(ctx, f.q, childTask), "workflow_stale_dispatch")
}

func TestWorkflowSquadFailedContributorCanContinueOnTheSameIssue(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	squad := f.Squad(t, "Same Issue squad", str(f.agent))
	member := f.Agent(t, "Backend member", str(f.runtime))
	f.SquadMember(t, squad, "agent", member)
	g := configureCollaborationNode(t, f, Assignee{Type: "squad", ID: squad}, NodeRunning, "in_review")
	leaderID := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "completed"})
	failedID := f.Task(t, member, testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "failed"})
	for _, id := range []string{leaderID, failedID} {
		if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(id), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
			t.Fatal(err)
		}
	}
	f.node.State, f.node.RunID = NodeRunning, uid(leaderID)
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	nodes := []db.SeeyonWorkflowNode{f.node}
	if _, err := refreshExecutionNodes(ctx, f.q, g, nodes); err != nil {
		t.Fatal(err)
	}
	if nodes[0].State != NodeBlocked || nodes[0].Reason != "workflow_run_failed" || nodes[0].RunID != uid(leaderID) {
		t.Fatalf("leader completion hid member failure or replaced main run: %+v", nodes)
	}
	comment := f.Comment(t, str(f.issue), "Continue the backend work on this same Issue")
	continued := f.supplement(t, ctx, f.issue, uid(member), comment)
	bound, err := f.q.SeeyonGetWorkflowRun(ctx, continued.ID)
	if err != nil || bound.Supplemental {
		t.Fatalf("real member continuation became read-only discussion: %+v %v", bound, err)
	}
	if err := GuardManagedTaskClaim(ctx, f.q, continued); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", continued.ID)
	node, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work"})
	if err != nil {
		t.Fatal(err)
	}
	nodes = []db.SeeyonWorkflowNode{node}
	if _, err := refreshExecutionNodes(ctx, f.q, g, nodes); err != nil {
		t.Fatal(err)
	}
	if nodes[0].State != NodeReview || nodes[0].RunID != uid(leaderID) || nodes[0].Round != 1 || nodes[0].DispatchEpoch != 1 {
		t.Fatalf("successful continuation remained blocked by historical failure: %+v", nodes)
	}
	if count := f.Count(t, "SELECT count(*) FROM issue WHERE parent_issue_id=$1", f.issue); count != 0 {
		t.Fatal("same-Issue team continuation created child tasks")
	}
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func TestNonCommentCollaborationKeepsPlannedNodeOwnership(t *testing.T) {
	for _, trigger := range []managedTaskTrigger{managedTaskOrdinary, managedTaskWakeup} {
		for _, state := range []string{NodeWaiting, NodeRunning} {
			t.Run(fmt.Sprintf("%d/%s", trigger, state), func(t *testing.T) {
				f := setupManagedGuard(t)
				ctx := context.Background()
				configureCollaborationNode(t, f, Assignee{Type: "agent", ID: str(f.agent)}, state, "todo")
				other := f.Agent(t, "Background collaborator", str(f.runtime))
				tx, err := f.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(ctx)
				q := f.q.WithTx(tx)
				input := db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: uid(other), RuntimeID: f.runtime, IssueID: f.issue, OriginatorUserID: uid(f.user), AccountableUserID: uid(f.user)}
				task, err := createManagedAgentTask(ctx, q, input, trigger, func() (db.AgentTaskQueue, error) { return q.CreateAgentTask(ctx, input) })
				if err != nil {
					t.Fatal(err)
				}
				if err = tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				binding, err := f.q.SeeyonGetWorkflowRun(ctx, task.ID)
				if err != nil || !binding.Supplemental {
					t.Fatalf("background collaborator acquired formal work: %+v %v", binding, err)
				}
				if err = GuardManagedTaskClaim(ctx, f.q, task); err != nil {
					t.Fatal(err)
				}
				node, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work"})
				if err != nil || node.State != state || node.RunID.Valid || node.Round != 1 {
					t.Fatalf("collaboration advanced/replaced planned execution: %+v %v", node, err)
				}
			})
		}
	}
}
