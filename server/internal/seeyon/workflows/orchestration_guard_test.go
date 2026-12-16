package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type managedGuardFixture struct {
	*apiFixture
	document, issue, agent, runtime pgtype.UUID
	node                            db.SeeyonWorkflowNode
}

func setupManagedGuard(t *testing.T) managedGuardFixture {
	t.Helper()
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtime := f.Runtime(t, "Managed worker runtime")
	agent := f.Agent(t, "Managed worker", runtime)
	parent := f.Issue(t, "Managed parent")
	issue := f.Issue(t, "Managed child", testutil.Cols{"parent_issue_id": parent, "status": "todo", "assignee_type": "agent", "assignee_id": agent})
	g := Graph{Nodes: []Node{{ID: "work", Title: "Work", Description: "Deliver the assigned change", Assignee: &Assignee{Type: "agent", ID: agent}, IssueID: issue}}, Edges: []Edge{}}
	d := f.request(t, "POST", "/references", map[string]any{"name": "Managed plan", "graph": g, "issue_id": parent}, 201)
	d = f.request(t, "POST", "/references/"+d["id"].(string)+"/apply", map[string]any{"version": version(d)}, 200)
	id := uid(d["id"].(string))
	raw, _ := json.Marshal(g)
	_, err := f.q.SeeyonCreateWorkflowExecution(ctx, db.SeeyonCreateWorkflowExecutionParams{State: ExecutionActive, WorkspaceID: uid(f.ws), DocumentID: id, PlanHash: SemanticPlanHash(uid(f.project), g), Graph: raw, ConfirmedBy: uid(f.user)})
	if err != nil {
		t.Fatal(err)
	}
	n := db.SeeyonWorkflowNode{WorkspaceID: uid(f.ws), DocumentID: id, NodeID: "work", Round: 1, DispatchEpoch: 1, IssueID: uid(issue), State: "ready", InputRounds: []byte("{}")}
	if err := putNode(ctx, f.q, n); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_run", "seeyon_workflow_operation", "seeyon_workflow_node", "seeyon_workflow_execution"} {
			_, _ = f.Pool.Exec(context.Background(), "DELETE FROM "+table+" WHERE workspace_id=$1", uid(f.ws))
		}
	})
	return managedGuardFixture{f, id, uid(issue), uid(agent), uid(runtime), n}
}

func guardCode(t *testing.T, err error, want string) {
	t.Helper()
	var failure *Failure
	if !errors.As(err, &failure) || failure.ErrorCode != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

func TestManagedGuardRejectsUnboundAndOldRoundClaims(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	id := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "queued"})
	task, err := f.q.GetAgentTask(ctx, uid(id))
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardManagedTaskClaim(ctx, f.q, task), "workflow_run_not_bound")
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: task.ID, WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	if err := GuardManagedTaskClaim(ctx, f.q, task); err != nil {
		t.Fatal(err)
	}
	f.node.Round = 2
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardManagedTaskClaim(ctx, f.q, task), "workflow_stale_round")
}

func TestManagedGuardRejectsDirectStartRerunAndOldCompletion(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	p := db.UpdateIssueParams{ID: issue.ID, Status: pgtype.Text{String: "done", Valid: true}, AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID, ProjectID: issue.ProjectID, ParentIssueID: issue.ParentIssueID}
	if err := GuardManagedIssueUpdate(ctx, f.q, issue, p); err != nil {
		t.Fatalf("member could not complete a waiting node: %v", err)
	}
	guardCode(t, GuardManagedRerun(ctx, f.q, issue), "workflow_rework_required")
	task := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "completed"})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(task), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	f.node.State = "running"
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	p.SourceTaskID = uid(task)
	if err := GuardManagedIssueUpdate(ctx, f.q, issue, p); err != nil {
		t.Fatal(err)
	}
	f.node.Round = 2
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardManagedIssueUpdate(ctx, f.q, issue, p), "workflow_stale_round")
}

func TestManagedGuardConcurrentStartReturnsOneDurableRun(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := WithManagedOperation(context.Background(), WorkflowOperation{DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: f.node.DispatchEpoch, Kind: "start"})
	var wg sync.WaitGroup
	ids := make(chan pgtype.UUID, 2)
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tx, err := f.Pool.Begin(ctx)
			if err != nil {
				errs <- err
				return
			}
			defer tx.Rollback(ctx)
			task, err := CreateManagedAgentTask(ctx, f.q.WithTx(tx), db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: f.agent, RuntimeID: f.runtime, IssueID: f.issue, OriginatorUserID: uid(f.user), AccountableUserID: uid(f.user)})
			if err == nil {
				err = tx.Commit(ctx)
			}
			if err != nil {
				errs <- err
				return
			}
			ids <- task.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var first pgtype.UUID
	for id := range ids {
		if first.Valid && first != id {
			t.Fatalf("duplicate runs %v and %v", first, id)
		}
		first = id
	}
	var count int
	if err := f.Pool.QueryRow(ctx, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", f.issue).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("created %d runs, want 1", count)
	}
	run, err := f.q.SeeyonGetWorkflowRun(ctx, first)
	if err != nil || run.Round != 1 || run.NodeID != "work" {
		t.Fatalf("run binding: %+v %v", run, err)
	}
}

func TestManagedGuardOrdinaryIssueKeepsExistingBehavior(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	id := f.Issue(t, "Ordinary task")
	issue, err := f.q.GetIssue(ctx, uid(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := GuardManagedRerun(ctx, f.q, issue); err != nil {
		t.Fatal(err)
	}
	p := db.UpdateIssueParams{ID: issue.ID, Status: pgtype.Text{String: "done", Valid: true}}
	if err := GuardManagedIssueUpdate(ctx, f.q, issue, p); err != nil {
		t.Fatal(err)
	}
}

func TestManagedGuardCreationReplaysBoundIssueAndRejectsOldCLI(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = ExistingManagedIssue(ctx, f.q, uid(f.ws), issue.ParentIssueID, pgtype.UUID{}, "work", "agent")
	guardCode(t, err, "workflow_managed_creation_required")
	ctx = WithManagedOperation(ctx, WorkflowOperation{DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: f.node.DispatchEpoch, Kind: "create"})
	existing, found, err := ExistingManagedIssue(ctx, f.q, uid(f.ws), issue.ParentIssueID, pgtype.UUID{}, "work", "member")
	if err != nil || !found || existing.ID != f.issue {
		t.Fatalf("replay = %v %t %v", existing.ID, found, err)
	}
	_, _, err = ExistingManagedIssue(ctx, f.q, uid(f.ws), issue.ParentIssueID, pgtype.UUID{}, "another-node", "member")
	guardCode(t, err, "workflow_operation_mismatch")
}

func TestHumanCanCompleteNodeWithoutSeparateAcceptanceButton(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=jsonb_set(graph,'{nodes,0,requires_confirmation}','true') WHERE document_id=$1", f.document)
	f.node.State = "review"
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	p := db.UpdateIssueParams{ID: issue.ID, Status: pgtype.Text{String: "done", Valid: true}, AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID, ProjectID: issue.ProjectID, ParentIssueID: issue.ParentIssueID}
	if err := GuardManagedIssueUpdate(ctx, f.q, issue, p); err != nil {
		t.Fatal(err)
	}
	accepted := WithManagedOperation(ctx, WorkflowOperation{DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: f.node.DispatchEpoch, Kind: "accept"})
	if err := GuardManagedIssueUpdate(accepted, f.q, issue, p); err != nil {
		t.Fatal(err)
	}
	issue.Status = "done"
	if err := GuardManagedIssueUpdate(ctx, f.q, issue, p); err != nil {
		t.Fatal(err)
	}
}

func TestChangingCompletedStatusFencesPreviousRunAndReactivatesExecution(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	oldRun := uid(f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "completed"}))
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: oldRun, WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	status := func(value string) {
		t.Helper()
		tx, err := f.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		q := f.q.WithTx(tx)
		issue, err := q.GetIssue(ctx, f.issue)
		if err != nil {
			t.Fatal(err)
		}
		write := WithIssueGuardContext(ctx)
		params := db.UpdateIssueParams{ID: issue.ID, Status: pgtype.Text{String: value, Valid: true}, AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID, ProjectID: issue.ProjectID, ParentIssueID: issue.ParentIssueID}
		if err := GuardIssueUpdate(write, q, params); err != nil {
			t.Fatal(err)
		}
		issue, err = q.UpdateIssue(write, params)
		if err != nil {
			t.Fatal(err)
		}
		if err := RecordManagedIssueUpdate(write, q, issue, pgtype.UUID{}, true); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	status("done")
	f.Exec(t, "UPDATE seeyon_workflow_execution SET state='completed' WHERE document_id=$1", f.document)
	status("in_progress")
	n, err := f.q.SeeyonWorkflowNodeForIssue(ctx, db.SeeyonWorkflowNodeForIssueParams{WorkspaceID: uid(f.ws), IssueID: f.issue})
	if err != nil || n.State != NodeWaiting || n.Round != 2 || n.ExecutionState != ExecutionActive {
		t.Fatalf("reopening did not reactivate the existing execution: %+v %v", n, err)
	}
	_, err = UpdateDerivedIssueStatus(ctx, f.q, db.UpdateIssueStatusParams{ID: f.issue, WorkspaceID: uid(f.ws), SourceTaskID: oldRun, Status: "done"})
	guardCode(t, err, "workflow_stale_round")
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil || issue.Status != "in_progress" {
		t.Fatalf("old run overwrote the reopened Issue: %+v %v", issue, err)
	}
}

func TestManagedGuardRejectsCancelledPredecessorBeforeNextReconcile(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	pre := f.Issue(t, "Predecessor", testutil.Cols{"status": "cancelled", "parent_issue_id": str(issue.ParentIssueID), "assignee_type": "member", "assignee_id": f.user})
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	g, err := DecodeGraph(d.Graph)
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes = append(g.Nodes, Node{ID: "pre", Title: "Predecessor", Description: "Review", Assignee: &Assignee{Type: "member", ID: f.user}, IssueID: pre})
	g.Edges = append(g.Edges, Edge{ID: "pre-work", Source: "pre", Target: "work", Kind: "dependency"})
	preNode := db.SeeyonWorkflowNode{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "pre", Round: 1, IssueID: uid(pre), State: "accepted", InputRounds: []byte("{}")}
	if err := putNode(ctx, f.q, preNode); err != nil {
		t.Fatal(err)
	}
	n, _, err := managedNode(ctx, f.q, issue)
	if err != nil {
		t.Fatal(err)
	}
	nodes := []db.SeeyonWorkflowNode{f.node, preNode}
	if ready, _ := DependencyReadiness(g, nodes, "work"); !ready {
		t.Fatal("fixture should show stale accepted projection")
	}
	guardCode(t, validateManagedDependencies(ctx, f.q, g, nodes, n), "workflow_dependencies_not_ready")
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", pre)
	if err := validateManagedDependencies(ctx, f.q, g, nodes, n); err != nil {
		t.Fatal(err)
	}
}

func TestManagedGuardClaimAndReworkCannotCrossUnsettledRound(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	t.Setenv("AUTH_PROVIDER", "ldap")
	id := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "queued"})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(id), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Q: f.q, TX: f.Pool}
	for _, status := range []string{"queued", "dispatched", "running"} {
		f.Exec(t, "UPDATE agent_task_queue SET status=$2 WHERE id=$1", id, status)
		task, err := f.q.GetAgentTask(ctx, uid(id))
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var claimErr, reworkErr error
		wg.Add(2)
		go func() { defer wg.Done(); claimErr = GuardManagedTaskClaim(ctx, f.q, task) }()
		go func() {
			defer wg.Done()
			_, reworkErr = o.Rework(ctx, uid(f.ws), f.document, uid(f.user), 1, "work", "Changed input")
		}()
		wg.Wait()
		if claimErr != nil {
			t.Fatalf("%s claim: %v", status, claimErr)
		}
		guardCode(t, reworkErr, "workflow_execution_unsettled")
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='cancelled',started_at=now(),completed_at=now(),ldap_stop_ack_at=NULL WHERE id=$1", id)
	_, err := o.Rework(ctx, uid(f.ws), f.document, uid(f.user), 1, "work", "Changed input")
	guardCode(t, err, "workflow_execution_unsettled")
	f.Exec(t, "UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1", id)
	s, err := o.Rework(ctx, uid(f.ws), f.document, uid(f.user), 1, "work", "Changed input")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Nodes) != 1 || s.Nodes[0].Round != 2 || s.Nodes[0].IssueID != str(f.issue) {
		t.Fatalf("rework lost identity: %+v", s)
	}
	old, err := f.q.GetAgentTask(ctx, uid(id))
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardManagedTaskClaim(ctx, f.q, old), "workflow_stale_round")
}

func TestManagedGuardEmptySelectionStillChecksSourceTask(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := WithSelection(context.Background(), "", 0, f.user)
	task := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "completed"})
	_, err := f.q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{TaskID: uid(task), DocumentID: f.document, WorkspaceID: uid(f.ws), Revision: 1, Text: "Plan"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = ExistingManagedIssue(ctx, f.q, uid(f.ws), pgtype.UUID{}, uid(task), "", "agent")
	guardCode(t, err, "workflow_managed_creation_required")
}

func TestManagedGuardNestedDelegationInheritsRoundAndBlocksRework(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	rootRun := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "completed"})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(rootRun), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	f.node.State = "running"
	f.node.RunID = uid(rootRun)
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	workerRuntime := f.Runtime(t, "Delegated worker runtime")
	worker := f.Agent(t, "Delegated worker", workerRuntime)
	child := f.Issue(t, "Internal team task", testutil.Cols{"parent_issue_id": str(f.issue), "status": "todo", "assignee_type": "agent", "assignee_id": worker})
	grandchild := f.Issue(t, "Nested team task", testutil.Cols{"parent_issue_id": child, "status": "todo", "assignee_type": "agent", "assignee_id": worker})
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	run, err := CreateManagedAgentTask(ctx, f.q.WithTx(tx), db.CreateAgentTaskParams{ID: dbid.NewV7(), IssueID: uid(grandchild), AgentID: uid(worker), RuntimeID: uid(workerRuntime), OriginatorUserID: uid(f.user), AccountableUserID: uid(f.user), DelegatedFromTaskID: uid(rootRun)})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	bound, err := f.q.SeeyonGetWorkflowRun(ctx, run.ID)
	if err != nil || bound.NodeID != "work" || bound.Round != 1 {
		t.Fatalf("nested binding: %+v %v", bound, err)
	}
	if err := GuardManagedTaskClaim(ctx, f.q, run); err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Q: f.q, TX: f.Pool}
	_, err = o.Rework(ctx, uid(f.ws), f.document, uid(f.user), 1, "work", "Replan team work")
	guardCode(t, err, "workflow_execution_unsettled")
	issue, err := f.q.GetIssue(ctx, uid(grandchild))
	if err != nil {
		t.Fatal(err)
	}
	p := db.UpdateIssueParams{ID: issue.ID, Status: pgtype.Text{String: "done", Valid: true}, AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID, ProjectID: issue.ProjectID, ParentIssueID: issue.ParentIssueID, SourceTaskID: run.ID}
	if err := GuardManagedIssueUpdate(ctx, f.q, issue, p); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", run.ID)
	if _, err = o.Rework(ctx, uid(f.ws), f.document, uid(f.user), 1, "work", "Replan team work"); err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardManagedIssueUpdate(ctx, f.q, issue, p), "workflow_stale_round")
	guardCode(t, GuardManagedTaskClaim(ctx, f.q, run), "workflow_stale_round")
}

func TestManagedGuardPromotionReceiptCommitsWithIssueAndPreventsReopen(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(map[bool]string{false: "rollback", true: "lost_response"}[commit], func(t *testing.T) {
			f := setupManagedGuard(t)
			ctx := WithManagedOperation(context.Background(), WorkflowOperation{DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: f.node.DispatchEpoch, Kind: "start"})
			original, err := f.q.GetIssue(ctx, f.issue)
			if err != nil {
				t.Fatal(err)
			}
			tx, err := f.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			q := f.q.WithTx(tx)
			params := db.UpdateIssueParams{ID: original.ID, Title: pgtype.Text{String: "Confirmed task scope", Valid: true}, Status: pgtype.Text{String: "todo", Valid: true}, AssigneeType: original.AssigneeType, AssigneeID: original.AssigneeID, ProjectID: original.ProjectID, ParentIssueID: original.ParentIssueID}
			if err := GuardIssueUpdate(ctx, q, params); err != nil {
				t.Fatal(err)
			}
			promoted, err := q.UpdateIssue(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			if err := RecordManagedIssueUpdate(ctx, q, promoted, pgtype.UUID{}, true); err != nil {
				t.Fatal(err)
			}
			if commit {
				err = tx.Commit(ctx)
			} else {
				err = tx.Rollback(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			node, err := f.q.SeeyonGetWorkflowExecutionNodeForIssue(ctx, db.SeeyonGetWorkflowExecutionNodeForIssueParams{WorkspaceID: uid(f.ws), IssueID: f.issue})
			if err != nil {
				t.Fatal(err)
			}
			if !commit {
				if node.DispatchedIssueRevision != 0 {
					t.Fatal("rolled-back promotion left receipt")
				}
				current, err := f.q.GetIssue(ctx, f.issue)
				if err != nil || current.Revision != original.Revision {
					t.Fatalf("rollback issue: %+v %v", current, err)
				}
				return
			}
			if node.DispatchedIssueRevision != promoted.Revision {
				t.Fatal("missing atomic promotion receipt")
			}
			f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", f.issue)
			current, err := f.q.GetIssue(ctx, f.issue)
			if err != nil {
				t.Fatal(err)
			}
			guardCode(t, GuardManagedIssueUpdate(ctx, f.q, current, params), "workflow_start_already_applied")
		})
	}
}

func TestManagedGuardPausePreservesAuthorizedQueuedRun(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := WithManagedOperation(context.Background(), WorkflowOperation{DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: f.node.DispatchEpoch, Kind: "start"})
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	task, err := CreateManagedAgentTask(ctx, f.q.WithTx(tx), db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: f.agent, RuntimeID: f.runtime, IssueID: f.issue, OriginatorUserID: uid(f.user), AccountableUserID: uid(f.user)})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Q: f.q, TX: f.Pool}
	paused, err := o.Pause(context.Background(), uid(f.ws), f.document, uid(f.user), 1, true)
	if err != nil || paused.State != "paused" {
		t.Fatalf("pause: %+v %v", paused, err)
	}
	if err := GuardManagedTaskClaim(context.Background(), f.q, task); err != nil {
		t.Fatalf("pause invalidated authorized queue: %v", err)
	}
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := managedNode(ctx, f.q, issue)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = managedNodePlan(ctx, f.q, n, issue, true)
	guardCode(t, err, "workflow_execution_not_active")
	resumed, err := o.Pause(context.Background(), uid(f.ws), f.document, uid(f.user), paused.Version, false)
	if err != nil || resumed.State != "active" {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	if err := GuardManagedTaskClaim(context.Background(), f.q, task); err != nil {
		t.Fatal(err)
	}
	persisted, err := f.q.GetAgentTask(ctx, task.ID)
	if err != nil || persisted.Status != "queued" {
		t.Fatalf("pause/resume cancelled queued run: %+v %v", persisted, err)
	}
}

func TestManagedNodeIgnoresStageButWaitsForManualBlocker(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	child, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	sibling := f.Issue(t, "Independent work", testutil.Cols{"parent_issue_id": str(child.ParentIssueID), "stage": 1})
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "UPDATE issue SET stage=2 WHERE workspace_id=$1 AND id=$2", child.WorkspaceID, child.ID); err != nil {
		t.Fatal(err)
	}
	q := f.q.WithTx(tx)
	check := func(want bool) {
		t.Helper()
		admission, err := q.GetIssueRunAdmission(ctx, child.ID)
		if err != nil || admission.Blocked != want {
			t.Fatalf("blocked=%v, want %v, err=%v", admission.Blocked, want, err)
		}
	}
	check(false)
	if err := q.AddIssueBlocker(ctx, db.AddIssueBlockerParams{WorkspaceID: child.WorkspaceID, IssueID: child.ID, BlockerIssueID: uid(sibling), CreatedByType: "member", CreatedByID: uid(f.user)}); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := q.RemoveIssueBlocker(ctx, db.RemoveIssueBlockerParams{WorkspaceID: child.WorkspaceID, IssueID: child.ID, BlockerIssueID: uid(sibling)}); err != nil {
		t.Fatal(err)
	}
	check(false)
	f.node.State = "released"
	if err := putNode(ctx, q, f.node); err != nil {
		t.Fatal(err)
	}
	check(true)
}
