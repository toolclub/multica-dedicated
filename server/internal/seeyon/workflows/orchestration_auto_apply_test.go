package workflows

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type planUpdateExecutor struct {
	*workflowTestExecutor
	acknowledge bool
	cancelled   []pgtype.UUID
}

func (x *planUpdateExecutor) CancelWorkflowRun(ctx context.Context, op WorkflowOperation, task pgtype.UUID) error {
	x.cancelled = append(x.cancelled, task)
	_, err := x.f.Pool.Exec(ctx, "UPDATE agent_task_queue SET status='cancelled',completed_at=now(),ldap_stop_ack_at=CASE WHEN $2 THEN now() ELSE NULL END WHERE id=$1", task, x.acknowledge)
	return err
}

func setupPlanUpdate(t *testing.T) (managedGuardFixture, *Orchestrator, Graph, *planUpdateExecutor, pgtype.UUID) {
	t.Helper()
	f := setupManagedGuard(t)
	ctx := context.Background()
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	g, err := DecodeGraph(mustWorkflow(t, f.q, f.ws, f.document).Graph)
	if err != nil {
		t.Fatal(err)
	}
	g.Description = "Use the original release branch"
	for _, id := range []string{"independent", "review"} {
		status, state := "backlog", NodeReady
		if id == "review" {
			status, state = "in_review", NodeReview
		}
		child := f.Issue(t, "Independent "+id, testutil.Cols{"parent_issue_id": str(issue.ParentIssueID), "project_id": str(issue.ProjectID), "assignee_type": "member", "assignee_id": f.user, "status": status})
		g.Nodes = append(g.Nodes, Node{ID: id, Title: "Independent " + id, Description: "Independent work", Assignee: &Assignee{Type: "member", ID: f.user}, IssueID: child})
		if err := putNode(ctx, f.q, db.SeeyonWorkflowNode{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: id, Round: 1, DispatchEpoch: 1, IssueID: uid(child), State: state, InputRounds: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(g)
	f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", f.document, raw)
	f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1", f.document, raw)
	f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", f.document, raw, SemanticPlanHash(issue.ProjectID, g))
	run := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "running", "started_at": "2026-11-12T00:00:00Z"})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(run), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	f.node.State, f.node.RunID = NodeRunning, uid(run)
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE issue SET status='in_progress' WHERE id=$1", f.issue)
	x := &planUpdateExecutor{workflowTestExecutor: &workflowTestExecutor{f: f.apiFixture, calls: map[string]int{}}}
	o := &Orchestrator{Q: f.q, TX: f.Pool, Executor: x}
	return f, o, g, x, uid(run)
}

func applyPlanUpdate(t *testing.T, f managedGuardFixture, g Graph) {
	t.Helper()
	d := mustWorkflow(t, f.q, f.ws, f.document)
	updated := f.request(t, "PATCH", "/references/"+str(f.document), map[string]any{"version": d.Version, "graph": g}, 200)
	f.request(t, "POST", "/references/"+str(f.document)+"/apply", map[string]any{"version": version(updated)}, 200)
}

func TestPlanUpdateNotesDoNotRestartRunningWork(t *testing.T) {
	f, o, g, x, primary := setupPlanUpdate(t)
	ctx := context.Background()
	g.Description = "Latest deployment notes: use release/new"
	applyPlanUpdate(t, f, g)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	if len(x.cancelled) != 0 {
		t.Fatal("notes cancelled real work")
	}
	e, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
	if err != nil || e.PlanHash != SemanticPlanHash(uid(f.project), g) {
		t.Fatalf("notes did not apply automatically: %+v %v", e, err)
	}
	n, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work"})
	if err != nil || n.RunID != primary || n.Round != 1 || n.DispatchEpoch != 1 || n.State != NodeRunning {
		t.Fatalf("notes reset active work: %+v %v", n, err)
	}
	if e.RequestContext == "" {
		t.Fatal("new notes lost request context")
	}
}

func TestPlanUpdateStopsAffectedRunsAndKeepsIndependentReceipts(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f, o, g, x, primary := setupPlanUpdate(t)
	ctx := context.Background()
	before, err := o.Status(ctx, uid(f.ws), f.document)
	before = mustStatus(t, before, err)
	var independent, review WorkflowOperation
	for _, node := range g.Nodes {
		if node.ID != "independent" && node.ID != "review" {
			continue
		}
		op := WorkflowOperation{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: node.ID, Round: 1, DispatchEpoch: 1, Generation: 1, Kind: OperationStart, Key: "keep-" + node.ID, PlanHash: before.PlanHash, OriginatorID: uid(f.user), IssueID: uid(node.IssueID), Node: node}
		if node.ID == "review" {
			op.Kind = OperationReviewNotify
			review = op
		} else {
			independent = op
		}
		raw, _ := json.Marshal(op)
		if _, err := f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: op.NodeID, Round: 1, Kind: op.Kind, OperationKey: op.Key, Payload: raw}); err != nil {
			t.Fatal(err)
		}
	}
	g.Nodes[0].Description = "Replace only this implementation input"
	applyPlanUpdate(t, f, g)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	if len(x.cancelled) != 1 || x.cancelled[0] != primary {
		t.Fatalf("wrong processes cancelled: %+v", x.cancelled)
	}
	status, err := o.Status(ctx, uid(f.ws), f.document)
	status = mustStatus(t, status, err)
	if status.PlanChanged || nodeState(t, status, "work").Round != 1 || !containsString(nodeState(t, status, "review").AllowedActions, OperationAccept) {
		t.Fatalf("pending stop froze independent acceptance or adopted too early: %+v", status)
	}
	claimed, err := o.prepare(ctx, uid(f.ws), f.document)
	if err != nil || claimed == nil || claimed.OperationKey != independent.Key {
		t.Fatalf("independent operation frozen: %+v %v", claimed, err)
	}
	result, err := x.ExecuteWorkflowOperation(ctx, independent)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.finish(ctx, *claimed, independent, result, nil); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1", primary)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	status, err = o.Status(ctx, uid(f.ws), f.document)
	status = mustStatus(t, status, err)
	if nodeState(t, status, "work").Round != 2 || nodeState(t, status, "work").IssueID != str(f.issue) || nodeState(t, status, "independent").Round != 1 {
		t.Fatalf("incremental adoption reset wrong work: %+v", status)
	}
	receipt, err := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: uid(f.ws), DocumentID: f.document, OperationKey: review.Key})
	if err != nil || receipt.State != OperationPending || receipt.PlanHash != status.PlanHash {
		t.Fatalf("independent pending receipt lost: %+v %v", receipt, err)
	}
}

func TestPlanUpdateLatestWinsCannotReuseAlreadyCancelledWork(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f, o, original, _, primary := setupPlanUpdate(t)
	ctx := context.Background()
	next := original
	next.Nodes = append([]Node{}, original.Nodes...)
	next.Nodes[0].Description = "Temporary changed input"
	applyPlanUpdate(t, f, next)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	applyPlanUpdate(t, f, original)
	_, pending, exists, err := pendingPlanUpdate(ctx, f.q, uid(f.ws), f.document)
	if err != nil || !exists || !containsString(pending.Affected, "work") {
		t.Fatalf("restoring text forgot irreversible stop: %+v %v", pending, err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1", primary)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	n, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work"})
	if err != nil || n.Round != 2 || n.RunID.Valid {
		t.Fatalf("cancelled result was reused: %+v %v", n, err)
	}
}

func TestPlanUpdateReworkReceiptLetsItsSourceFinishAndKeepsNewestRequest(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f, o, _, x, primary := setupPlanUpdate(t)
	ctx := context.Background()
	x.acknowledge = true
	mika := f.Agent(t, "Rework coordinator", str(f.runtime))
	comment := f.Comment(t, str(f.issue), "Review these findings and request rework")
	caller := f.supplement(t, ctx, f.issue, uid(mika), comment)
	f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", caller.ID)
	request := WithTaskSelection(WithOperationActor(ctx, "agent", uid(mika), caller.ID), str(caller.ID))
	initial, err := o.Status(ctx, uid(f.ws), f.document)
	initial = mustStatus(t, initial, err)
	accepted, err := o.QueueWorkflowRework(request, uid(f.ws), f.document, uid(f.user), initial.Version, "work", "Replace the previous implementation")
	accepted = mustStatus(t, accepted, err)
	first, intent, pending, err := pendingPlanUpdate(ctx, f.q, uid(f.ws), f.document)
	if err != nil || !pending || intent.ActorType != "agent" || intent.ActorID != uid(mika) || !containsString(intent.Sources, str(caller.ID)) || accepted.Version <= initial.Version {
		t.Fatalf("missing durable caller receipt: %+v %+v %v", intent, accepted, err)
	}
	merged, err := o.QueueWorkflowRework(request, uid(f.ws), f.document, uid(f.user), initial.Version, "work", "Additional correction on the same pending round")
	accepted = mustStatus(t, merged, err)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	if len(x.cancelled) != 1 || x.cancelled[0] != primary {
		t.Fatalf("requesting conversation was cancelled before receiving its receipt: %+v", x.cancelled)
	}
	if err := GuardManagedTaskClaim(ctx, f.q, caller); err != nil {
		t.Fatalf("pending update froze supplemental discussion: %v", err)
	}
	latest, err := o.QueueWorkflowRework(request, uid(f.ws), f.document, uid(f.user), accepted.Version, "work", "Newest findings on the same applied revision")
	latest = mustStatus(t, latest, err)
	second, newest, pending, err := pendingPlanUpdate(ctx, f.q, uid(f.ws), f.document)
	if err != nil || !pending || first.OperationKey != second.OperationKey || newest.ReworkReason != "Newest findings on the same applied revision" || len(newest.ReworkReasons["work"]) != 3 {
		t.Fatalf("same-revision rework request disappeared: %+v %v", newest, err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", caller.ID)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	n, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work"})
	if err != nil || n.Round != 2 || n.DispatchEpoch != 2 || n.RunID.Valid {
		t.Fatalf("source did not finish before adopting rework: %+v %v", n, err)
	}
	_, _, pending, err = pendingPlanUpdate(ctx, f.q, uid(f.ws), f.document)
	if err != nil || pending {
		t.Fatalf("rework receipt remained pending: %t %v", pending, err)
	}
}

func TestPlanUpdatePreservesManualPauseAndReopensCompletedParent(t *testing.T) {
	for _, state := range []string{ExecutionPaused, ExecutionCompleted} {
		t.Run(state, func(t *testing.T) {
			f, o, g, _, primary := setupPlanUpdate(t)
			ctx := context.Background()
			f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", primary)
			f.Exec(t, "UPDATE seeyon_workflow_execution SET state=$2 WHERE document_id=$1", f.document, state)
			if state == ExecutionCompleted {
				d := mustWorkflow(t, f.q, f.ws, f.document)
				f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", d.IssueID)
			}
			g.Nodes[0].Description = "New scoped delivery"
			applyPlanUpdate(t, f, g)
			if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
				t.Fatal(err)
			}
			e, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
			if err != nil {
				t.Fatal(err)
			}
			if state == ExecutionPaused && e.State != ExecutionPaused {
				t.Fatal("automatic Apply resumed manual pause")
			}
			if state == ExecutionCompleted {
				if e.State != ExecutionActive {
					t.Fatal("completed execution did not accept new scoped work")
				}
				claimed, err := o.prepare(ctx, uid(f.ws), f.document)
				if err != nil || claimed == nil || claimed.Kind != OperationReopenParent {
					t.Fatalf("new work bypassed native parent reopen: %+v %v", claimed, err)
				}
			}
		})
	}
}

func TestPlanUpdateRecoversPreviouslyAppliedFrozenExecution(t *testing.T) {
	f, o, g, x, primary := setupPlanUpdate(t)
	ctx := context.Background()
	g.Description = "Previously applied deployment guidance"
	raw, _ := json.Marshal(g)
	// Simulate an existing applied revision saved before durable auto-Apply was
	// introduced. Its old execution remains valid; no draft is being activated.
	f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", f.document, raw)
	d := mustWorkflow(t, f.q, f.ws, f.document)
	f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1 AND revision=$3", f.document, raw, d.ActiveRevision.Int32)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	e, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
	if err != nil || e.PlanHash != SemanticPlanHash(uid(f.project), g) || len(x.cancelled) != 0 {
		t.Fatalf("old applied update did not recover without rerunning: %+v %v", e, err)
	}
	n, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work"})
	if err != nil || n.RunID != primary || n.Round != 1 {
		t.Fatal("legacy recovery reset existing work")
	}
	// A reference without an execution must stay a reference, even if applied.
	f.Exec(t, "DELETE FROM seeyon_workflow_operation WHERE document_id=$1", f.document)
	f.Exec(t, "DELETE FROM seeyon_workflow_execution WHERE document_id=$1", f.document)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	if count := f.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", f.document); count != 0 {
		t.Fatal("legacy reference silently activated")
	}
}

func TestPlanUpdateKeepsExpiredIndependentOperationClaimable(t *testing.T) {
	f, o, g, _, _ := setupPlanUpdate(t)
	ctx := context.Background()
	before, err := o.Status(ctx, uid(f.ws), f.document)
	before = mustStatus(t, before, err)
	definition := g.Nodes[2]
	op := WorkflowOperation{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: definition.ID, Round: 1, DispatchEpoch: 1, Generation: 1, Kind: OperationReviewNotify, Key: "expired-unrelated-review", PlanHash: before.PlanHash, OriginatorID: uid(f.user), IssueID: uid(definition.IssueID), Node: definition}
	raw, _ := json.Marshal(op)
	if _, err := f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: op.NodeID, Round: 1, Kind: op.Kind, OperationKey: op.Key, Payload: raw}); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET state='working',attempts=2,lease_until=now()-interval '1 second' WHERE operation_key=$1", op.Key)
	g.Description = "New informational deployment notes"
	applyPlanUpdate(t, f, g)
	if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
		t.Fatal(err)
	}
	claimed, err := o.prepare(ctx, uid(f.ws), f.document)
	if err != nil || claimed == nil || claimed.OperationKey != op.Key || claimed.Attempts != 3 || claimed.PlanHash != SemanticPlanHash(uid(f.project), g) {
		t.Fatalf("expired independent operation became unclaimable after adoption: %+v %v", claimed, err)
	}
}

func TestWaitingNodeRenameKeepsRoundAndCustomIssueTitles(t *testing.T) {
	f, o, id, g, _ := setupOrchestration(t)
	ctx := t.Context()
	ws, doc := uid(f.ws), uid(id)
	before := setupMatrixGraph(t, f, o, id, g)
	for i, n := range g.Nodes {
		if n.ID == "a" {
			continue
		}
		issueTitle := n.Title
		if n.ID == "c" {
			issueTitle = "Member supplied title"
		}
		f.Exec(t, "UPDATE issue SET title=$2 WHERE id=$1", n.IssueID, issueTitle)
		if n.ID != "d" {
			f.Exec(t, "INSERT INTO seeyon_workflow_operation(workspace_id,document_id,operation_key,node_id,round,kind,state,payload,result) VALUES ($1,$2,$3,$4,1,'create','completed','{}',jsonb_build_object('issue_id',$5::text))", ws, doc, "create:"+n.ID, n.ID, n.IssueID)
		}
		g.Nodes[i].Title = "Updated " + n.ID
	}
	ref := mustWorkflow(t, f.q, f.ws, doc)
	path := "/references/" + id
	updated := f.request(t, "PATCH", path, map[string]any{"version": ref.Version, "graph": g}, 200)
	f.request(t, "POST", path+"/apply", map[string]any{"version": version(updated)}, 200)
	after, err := o.Reconcile(ctx, ws, doc)
	after = mustStatus(t, after, err)
	for key, title := range map[string]string{"b": "Updated b", "c": "Member supplied title", "d": "Node d"} {
		n := nodeState(t, after, key)
		if n.Round != 1 || n.State != NodeWaiting || n.IssueID != nodeState(t, before, key).IssueID {
			t.Errorf("rename restarted %s: %+v", key, n)
		}
		issue, err := f.q.GetIssue(ctx, uid(n.IssueID))
		if err != nil || issue.Title != title {
			t.Errorf("%s title %q, wanted %q: %v", key, issue.Title, title, err)
		}
	}
}
