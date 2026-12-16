package workflows

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"strings"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestIndependentReworkPreservesQueuedRework(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f, o, _, _, primary := setupPlanUpdate(t)
	ctx := context.Background()
	ws := uid(f.ws)
	before, err := o.Status(ctx, ws, f.document)
	before = mustStatus(t, before, err)
	queued, err := o.QueueWorkflowRework(ctx, ws, f.document, uid(f.user), before.Version, "work", "Correct the running implementation")
	queued = mustStatus(t, queued, err)
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatal(err)
	}
	run, err := f.q.GetAgentTask(ctx, primary)
	if err != nil || run.Status != RunCancelled {
		t.Fatalf("running task was not stopped: %+v %v", run, err)
	}
	_, err = o.Rework(ctx, ws, f.document, uid(f.user), queued.Version, "independent", "Independent correction")
	if err != nil {
		t.Fatal(err)
	}
	_, intent, pending, err := pendingPlanUpdate(ctx, f.q, ws, f.document)
	if err != nil || !pending || !containsString(intent.Restart, "work") {
		t.Fatalf("independent rework erased pending work: %+v %v", intent, err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1", primary)
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatal(err)
	}
	after, err := o.Status(ctx, ws, f.document)
	after = mustStatus(t, after, err)
	if nodeState(t, after, "work").Round != 2 || nodeState(t, after, "independent").Round != 2 {
		t.Fatalf("one branch failed to rework: %+v", after)
	}
}

func TestPlanUpdateSurvivesUnrelatedAcceptedIssueDeletion(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f, o, g, _, primary := setupPlanUpdate(t)
	ctx := context.Background()
	ws := uid(f.ws)
	g.Nodes[0].Description = "Updated implementation scope"
	applyPlanUpdate(t, f, g)
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatal(err)
	}
	var deleted string
	for _, node := range g.Nodes {
		if node.ID == "review" {
			deleted = node.IssueID
		}
	}
	f.Exec(t, "UPDATE seeyon_workflow_node SET state='accepted' WHERE document_id=$1 AND node_id='review'", f.document)
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", deleted)
	issue, err := f.q.GetIssue(ctx, uid(deleted))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := IssueDeleted(ctx, f.q.WithTx(tx), issue); err != nil {
		t.Fatalf("unaffected accepted task must remain deletable: %v", err)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM issue WHERE id=$1", issue.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1", primary)
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatalf("association-only revision stranded pending synchronization: %v", err)
	}
	after, err := o.Status(ctx, ws, f.document)
	after = mustStatus(t, after, err)
	if after.PlanUpdatePending || nodeState(t, after, "work").Round != 2 || nodeState(t, after, "review").IssueID != "" {
		t.Fatalf("pending update did not finish or revived deleted issue: %+v", after)
	}
}

func TestAcceptanceIgnoresUnrelatedAppliedVersion(t *testing.T) {
	f, o, g, _, _ := setupPlanUpdate(t)
	ctx := context.Background()
	ws := uid(f.ws)
	before, err := o.Status(ctx, ws, f.document)
	before = mustStatus(t, before, err)
	review := nodeState(t, before, "review")
	issue, err := f.q.GetIssue(ctx, uid(review.IssueID))
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes[0].Description = "An unrelated implementation change"
	applyPlanUpdate(t, f, g)
	after, err := o.Accept(ctx, ws, f.document, uid(f.user), before.Version, "review", review.Round, issue.Revision)
	if err != nil {
		t.Fatalf("independent applied revision blocked current-node acceptance: %v", err)
	}
	if nodeState(t, after, "review").Reason != ReasonAcceptancePending {
		t.Fatalf("acceptance was not durably queued: %+v", after)
	}
	row, err := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: f.document, NodeID: "review"})
	if err != nil || row.Round != review.Round {
		t.Fatalf("accept changed delivery round: %+v %v", row, err)
	}
}

func TestIndependentReworkUsesObservedVersionAsMergeIdentity(t *testing.T) {
	f, o, g, _, _ := setupPlanUpdate(t)
	ctx := context.Background()
	ws := uid(f.ws)
	before, err := o.Status(ctx, ws, f.document)
	before = mustStatus(t, before, err)
	g.Nodes[0].Description = "Changed by a different collaborator"
	applyPlanUpdate(t, f, g)
	after, err := o.Rework(ctx, ws, f.document, uid(f.user), before.Version, "independent", "Correct this independent node")
	after = mustStatus(t, after, err)
	if nodeState(t, after, "independent").Round != 2 {
		t.Fatalf("independent work not accepted: %+v", after)
	}
	repeated, err := o.Rework(ctx, ws, f.document, uid(f.user), before.Version, "independent", "Retry after a lost response")
	repeated = mustStatus(t, repeated, err)
	if repeated.Version != after.Version || nodeState(t, repeated, "independent").Round != 2 {
		t.Fatalf("lost response caused a second rework: %+v", repeated)
	}
	observed := WithNodeCommandObservation(ctx, 1, 1)
	repeated, err = o.Rework(observed, ws, f.document, uid(f.user), after.Version, "independent", "An older node observation")
	repeated = mustStatus(t, repeated, err)
	if nodeState(t, repeated, "independent").Round != 2 {
		t.Fatalf("old node observation changed new round: %+v", repeated)
	}
}

func TestPlanUpdateSurvivesAutomaticChildAssociation(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f, o, g, _, primary := setupPlanUpdate(t)
	ctx := context.Background()
	ws := uid(f.ws)
	g.Nodes[0].Description = "Updated implementation while an automatic association finishes"
	applyPlanUpdate(t, f, g)
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatal(err)
	}
	d := mustWorkflow(t, f.q, f.ws, f.document)
	childID := g.Nodes[2].IssueID
	// A legacy association repair may finish after the plan was applied.
	g.Nodes[2].IssueID = ""
	raw, _ := json.Marshal(g)
	f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", f.document, raw)
	f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1 AND revision=$3", f.document, raw, d.ActiveRevision.Int32)
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := BindCreatedChild(ctx, f.q.WithTx(tx), ws, d.IssueID, uid(childID), "member", pgtype.Text{String: "member", Valid: true}, uid(f.user), "review", uid(f.user), pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1", primary)
	if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
		t.Fatalf("automatic association stranded pending update: %v", err)
	}
	after, err := o.Status(ctx, ws, f.document)
	after = mustStatus(t, after, err)
	if after.PlanUpdatePending || nodeState(t, after, "work").Round != 2 || nodeState(t, after, "review").IssueID != childID {
		t.Fatalf("association or rework lost: %+v", after)
	}
}

func TestConcurrentReworkReasonsReachOnlyTheirCurrentNodes(t *testing.T) {
	for _, queuedPeer := range []bool{false, true} {
		name := "direct peer"
		if queuedPeer {
			name = "queued peer"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("AUTH_PROVIDER", "ldap")
			f, o, g, x, _ := setupPlanUpdate(t)
			x.acknowledge = true
			ctx := context.Background()
			ws := uid(f.ws)
			before, err := o.Status(ctx, ws, f.document)
			before = mustStatus(t, before, err)
			_, err = o.QueueWorkflowRework(ctx, ws, f.document, uid(f.user), before.Version, "work", "A: preserve the selected department scope")
			if err != nil {
				t.Fatal(err)
			}
			if queuedPeer {
				_, err = o.QueueWorkflowRework(ctx, ws, f.document, uid(f.user), before.Version, "independent", "B: retain the export test cases")
			} else {
				_, err = o.Rework(ctx, ws, f.document, uid(f.user), before.Version, "independent", "B: retain the export test cases")
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = o.QueueWorkflowRework(ctx, ws, f.document, uid(f.user), before.Version, "work", "A: include nested departments")
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
					t.Fatal(err)
				}
			}
			execution, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: f.document})
			if err != nil {
				t.Fatal(err)
			}
			a := dispatchWorkflowRequestContext(execution.RequestContext, "work", 2)
			b := dispatchWorkflowRequestContext(execution.RequestContext, "independent", 2)
			if !strings.Contains(a, "A: preserve") || !strings.Contains(a, "A: include") || strings.Contains(a, "B: retain") {
				t.Fatalf("A lost or borrowed reasons: %s", a)
			}
			if !strings.Contains(b, "B: retain") || strings.Contains(b, "A: preserve") {
				t.Fatalf("B lost or borrowed reasons: %s", b)
			}
			if strings.Contains(dispatchWorkflowRequestContext(execution.RequestContext, "work", 3), "A: preserve") {
				t.Fatal("old round's correction leaked to a different round")
			}
			g.Description = "Latest release notes without restarting unfinished work"
			applyPlanUpdate(t, f, g)
			if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
				t.Fatal(err)
			}
			latest, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: f.document})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(dispatchWorkflowRequestContext(latest.RequestContext, "independent", 2), "B: retain") {
				t.Fatal("unrelated Apply dropped a still-current correction")
			}
		})
	}
}

func TestOldNodeObservationKeepsAdditionalCorrectionInUnstartedRound(t *testing.T) {
	f, o, _, _, _ := setupPlanUpdate(t)
	ctx := context.Background()
	ws := uid(f.ws)
	original, err := o.Status(ctx, ws, f.document)
	original = mustStatus(t, original, err)
	first, err := o.Rework(ctx, ws, f.document, uid(f.user), original.Version, "independent", "First reviewer: preserve headings")
	first = mustStatus(t, first, err)
	other := f.User(t, "Second reviewer", "second-rework-"+f.ws+"@example.test")
	f.Member(t, f.ws, other, "member")
	old := WithNodeCommandObservation(ctx, 1, 1)
	merged, err := o.Rework(old, ws, f.document, uid(other), original.Version, "independent", "Second reviewer: include export coverage")
	merged = mustStatus(t, merged, err)
	if nodeState(t, merged, "independent").Round != 2 || merged.Version != first.Version {
		t.Fatalf("correction unexpectedly restarted pending round: %+v", merged)
	}
	execution, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	text := dispatchWorkflowRequestContext(execution.RequestContext, "independent", 2)
	if !strings.Contains(text, "First reviewer:") || !strings.Contains(text, "Second reviewer:") {
		t.Fatalf("review correction disappeared: %s", text)
	}
	if f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND payload->>'merged'='true' AND payload->>'actor_id'=$2", f.document, other) != 1 {
		t.Fatal("merged review lost its actor receipt")
	}
	before := execution.RequestContext
	_, err = o.QueueWorkflowRework(old, ws, f.document, uid(other), original.Version, "independent", "Second reviewer: include export coverage")
	if err != nil {
		t.Fatal(err)
	}
	execution, err = f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	if execution.RequestContext != before {
		t.Fatal("same correction duplicated its context")
	}
}

func TestOldObservationKeepsNewRequirementsVisibleOnRunningRound(t *testing.T) {
	f, o, _, _, primary := setupPlanUpdate(t)
	ctx := context.Background()
	ws := uid(f.ws)
	f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", primary)
	before, err := o.Status(ctx, ws, f.document)
	before = mustStatus(t, before, err)
	_, err = o.Rework(ctx, ws, f.document, uid(f.user), before.Version, "work", "Keep the first review correction")
	if err != nil {
		t.Fatal(err)
	}
	active := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "running", "started_at": "2026-11-12T01:00:00Z"})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(active), WorkspaceID: ws, DocumentID: f.document, NodeID: "work", Round: 2, DispatchEpoch: 2}); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE seeyon_workflow_node SET run_id=$2,state='running',dispatched_issue_revision=1 WHERE document_id=$1 AND node_id='work'", f.document, active)
	current, err := o.Status(ctx, ws, f.document)
	current = mustStatus(t, current, err)
	count := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE workspace_id=$1", ws)
	merged, err := o.Rework(WithNodeCommandObservation(ctx, 1, 1), ws, f.document, uid(f.user), before.Version, "work", "Also preserve the explicit export selection")
	merged = mustStatus(t, merged, err)
	node := nodeState(t, merged, "work")
	if node.Round != 2 || node.DispatchEpoch != 2 || node.RunID != active || merged.Version != current.Version || merged.Generation != current.Generation {
		t.Fatalf("recording requirements restarted current work: %+v", merged)
	}
	if !containsString(node.ReworkRequests, "Keep the first review correction") || !containsString(node.ReworkRequests, "Also preserve the explicit export selection") {
		t.Fatalf("running requirements are not visible to CLI/Mika/UI: %+v", node.ReworkRequests)
	}
	if f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE workspace_id=$1", ws) != count {
		t.Fatal("recording a requirement dispatched another run")
	}
	run, err := f.q.GetAgentTask(ctx, uid(active))
	if err != nil || run.Status != "running" {
		t.Fatalf("current process was interrupted: %+v %v", run, err)
	}
	ex, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dispatchWorkflowRequestContext(ex.RequestContext, "work", 2), "explicit export selection") {
		t.Fatal("current node context lost the appended requirement")
	}
	if strings.Contains(dispatchWorkflowRequestContext(ex.RequestContext, "review", 1), "explicit export selection") {
		t.Fatal("requirement leaked into an unrelated node")
	}
}

func TestNewOldWindowReasonReworksAcceptedRoundAndReplaysOnce(t *testing.T) {
	for _, queued := range []bool{false, true} {
		name := "direct"
		if queued {
			name = "queued"
		}
		t.Run(name, func(t *testing.T) {
			f, o, _, _, primary := setupPlanUpdate(t)
			ctx := context.Background()
			ws := uid(f.ws)
			f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", primary)
			original, err := o.Status(ctx, ws, f.document)
			original = mustStatus(t, original, err)
			d := mustWorkflow(t, f.q, f.ws, f.document)
			markComplete := func() {
				f.Exec(t, "UPDATE seeyon_workflow_node SET state='accepted',accepted_issue_revision=1 WHERE document_id=$1", f.document)
				f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1 OR parent_issue_id=$1", d.IssueID)
				f.Exec(t, "UPDATE seeyon_workflow_execution SET state='completed' WHERE document_id=$1", f.document)
			}
			request := func(reason string) ExecutionStatus {
				var got ExecutionStatus
				var err error
				if queued {
					got, err = o.QueueWorkflowRework(WithNodeCommandObservation(ctx, 1, 1), ws, f.document, uid(f.user), original.Version, "work", reason)
				} else {
					got, err = o.Rework(WithNodeCommandObservation(ctx, 1, 1), ws, f.document, uid(f.user), original.Version, "work", reason)
				}
				got = mustStatus(t, got, err)
				if queued {
					if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
						t.Fatal(err)
					}
					got, err = o.Status(ctx, ws, f.document)
					got = mustStatus(t, got, err)
				}
				return got
			}
			markComplete()
			first := request("First delivered correction")
			if nodeState(t, first, "work").Round != 2 {
				t.Fatalf("first correction not reworked: %+v", first)
			}
			// Complete the parent's durable reopen before simulating round-two delivery.
			for _, row := range mustOperations(t, f.q, ws, f.document) {
				if row.Kind == OperationReopenParent && row.State == OperationPending {
					if err := f.q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ws, DocumentID: f.document, OperationKey: row.OperationKey, Result: []byte("{}")}); err != nil {
						t.Fatal(err)
					}
				}
			}
			markComplete()
			second := request("A different new finding after the second delivery")
			if nodeState(t, second, "work").Round != 3 {
				t.Fatalf("new old-window finding was only noted on accepted work: %+v", second)
			}
			if f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='reopen_parent'", f.document) != 2 {
				t.Fatal("a new completed-parent correction reused an old reopen receipt")
			}
			replay := request(" A different new finding after the second delivery ")
			if nodeState(t, replay, "work").Round != 3 || replay.Version != second.Version || replay.Generation != second.Generation {
				t.Fatalf("same request created a fourth round: %+v", replay)
			}
		})
	}
}

func mustOperations(t *testing.T, q *db.Queries, ws, id pgtype.UUID) []db.SeeyonWorkflowOperation {
	t.Helper()
	rows, err := q.SeeyonListWorkflowOperations(context.Background(), db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: id})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}
