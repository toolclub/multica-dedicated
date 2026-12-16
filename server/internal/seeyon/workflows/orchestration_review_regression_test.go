package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestReviewCompletedExecutionParentCleanupDoesNotRestart(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	for _, def := range g.Nodes {
		setWorkflowIssueState(t, f, g, def.ID, "done")
	}
	nodes, e := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	for _, n := range nodes {
		n.State = NodeAccepted
		n.AcceptedIssueRevision = 2
		if e = putNode(ctx, f.q, n); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = f.q.SeeyonSetWorkflowExecutionState(ctx, db.SeeyonSetWorkflowExecutionStateParams{WorkspaceID: ws, DocumentID: doc, State: ExecutionCompleted}); e != nil {
		t.Fatal(e)
	}
	before, e := o.Status(ctx, ws, doc)
	before = mustStatus(t, before, e)
	d, e := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
	if e != nil {
		t.Fatal(e)
	}
	parent, e := f.q.GetIssue(ctx, d.IssueID)
	if e != nil {
		t.Fatal(e)
	}
	if e = IssueDeleted(ctx, f.q, parent); e != nil {
		t.Fatal(e)
	}
	after, e := o.Status(ctx, ws, doc)
	after = mustStatus(t, after, e)
	if after.State != ExecutionCompleted || after.Generation != before.Generation || after.Blocker != "" {
		t.Fatalf("cleanup reopened completed execution: %+v", after)
	}
	after, e = o.Confirm(ctx, ws, doc, user, after.PlanHash, false)
	after = mustStatus(t, after, e)
	for _, n := range after.Nodes {
		if n.State != NodeAccepted || n.Round != 1 {
			t.Fatalf("cleanup confirmation restarted delivered work: %+v", n)
		}
	}
}
func TestReviewParentDeletedStatePreservesCompletion(t *testing.T) {
	for _, kind := range []ExecutionEventKind{ExecutionParentDeleted, ExecutionParentClosed} {
		before := db.SeeyonWorkflowExecution{State: ExecutionCompleted, Generation: 7}
		after, e := NextExecution(before, ExecutionEvent{Kind: kind})
		if e != nil || after.State != ExecutionCompleted || after.Reason != "" || after.Generation != 7 {
			t.Fatalf("%s reopens completed execution: %+v %v", kind, after, e)
		}
	}
}
func TestReviewRetryPreservesHistoricalCompletedReceipt(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	n, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "a"})
	if e != nil {
		t.Fatal(e)
	}
	n.State = NodeBlocked
	if e = putNode(ctx, f.q, n); e != nil {
		t.Fatal(e)
	}
	_, e = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "historical-start", NodeID: "a", Round: 0, Kind: OperationStart, Payload: []byte(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "historical-start", Result: []byte(`{"receipt":"keep"}`)}); e != nil {
		t.Fatal(e)
	}
	if _, e = o.Retry(ctx, ws, doc, uid(f.user), 1, "a"); e != nil {
		t.Fatal(e)
	}
	row, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "historical-start"})
	if e != nil || row.State != OperationCompleted || string(row.Result) != `{"receipt": "keep"}` {
		t.Fatalf("retry rewrote audit history: %+v %v", row, e)
	}
}
func TestReviewStaleFinishCannotChangeCurrentReason(t *testing.T) {
	for _, state := range []string{NodeReady, NodeAccepted, NodeRetired, NodeReleased} {
		t.Run(state, func(t *testing.T) {
			f, o, id, _ := confirmedFixture(t)
			ctx := context.Background()
			ws, doc := uid(f.ws), uid(id)
			op := WorkflowOperation{Key: "old-accept", WorkspaceID: ws, DocumentID: doc, NodeID: "a", Round: 1, DispatchEpoch: 1, Kind: OperationAccept}
			raw, _ := json.Marshal(op)
			_, e := f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, NodeID: "a", Round: 1, Kind: op.Kind, Payload: raw})
			if e != nil {
				t.Fatal(e)
			}
			claimed, e := f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
			if e != nil {
				t.Fatal(e)
			}
			n, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "a"})
			if e != nil {
				t.Fatal(e)
			}
			n.State = state
			n.DispatchEpoch = 2
			n.Reason = "current_reason"
			if e = putNode(ctx, f.q, n); e != nil {
				t.Fatal(e)
			}
			if e = o.finish(ctx, claimed, op, WorkflowOperationResult{IssueID: n.IssueID}, nil); e != nil {
				t.Fatal(e)
			}
			current, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "a"})
			if e != nil || current.Reason != "current_reason" || current.State != state {
				t.Fatalf("stale completion damaged current state/reason: %+v %v", current, e)
			}
		})
	}
}
func TestReviewUnconfirmedCommandsReturnTypedConflict(t *testing.T) {
	f, o, id, _, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	cases := map[string]func() (ExecutionStatus, error){"pause": func() (ExecutionStatus, error) { return o.Pause(ctx, ws, doc, user, 1, true) }, "rework": func() (ExecutionStatus, error) { return o.Rework(ctx, ws, doc, user, 1, "a", "reason") }, "accept": func() (ExecutionStatus, error) { return o.Accept(ctx, ws, doc, user, 1, "a", 1, 1) }, "takeover": func() (ExecutionStatus, error) { return o.Takeover(ctx, ws, doc, user, 1, "a") }, "retry": func() (ExecutionStatus, error) { return o.Retry(ctx, ws, doc, user, 1, "a") }, "recover": func() (ExecutionStatus, error) { return o.RetryAbandoned(ctx, ws, doc, user, 1) }}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) { _, err := run(); guardCode(t, err, "workflow_execution_not_confirmed") })
	}
}
func TestReviewUnavailableParentCreationIsQuiet(t *testing.T) {
	for _, state := range []string{OperationAbandoned, OperationFailed, OperationSuperseded} {
		t.Run(state, func(t *testing.T) {
			f, o, id, _ := confirmedFixture(t)
			ctx := context.Background()
			ws, doc := uid(f.ws), uid(id)
			s, e := o.Status(ctx, ws, doc)
			s = mustStatus(t, s, e)
			f.Exec(t, "UPDATE seeyon_workflow_document SET issue_id=NULL WHERE id=$1", doc)
			op := WorkflowOperation{Key: fmt.Sprintf("create_parent:%d:%s", s.Generation, s.PlanHash), WorkspaceID: ws, DocumentID: doc, Generation: s.Generation, PlanHash: s.PlanHash, Kind: OperationCreateParent}
			raw, _ := json.Marshal(op)
			_, e = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, Kind: op.Kind, Payload: raw})
			if e != nil {
				t.Fatal(e)
			}
			f.Exec(t, "UPDATE seeyon_workflow_operation SET state=$4,lease_until=now()+interval '30 seconds' WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3", ws, doc, op.Key, state)
			claimed, e := o.prepare(ctx, ws, doc)
			if e != nil || claimed != nil {
				t.Fatalf("nonclaimable parent intent produced a worker error: %+v %v", claimed, e)
			}
		})
	}
}
func TestReviewDuplicateAcceptanceDoesNotCreateSecondIntent(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "in_review")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	issue, e := f.q.GetIssue(ctx, uid(g.Nodes[0].IssueID))
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Accept(ctx, ws, doc, user, s.Version, "a", 1, issue.Revision)
	s = mustStatus(t, s, e)
	claimed, claimErr := o.prepare(ctx, ws, doc)
	if claimErr != nil || claimed == nil || claimed.Kind != OperationAccept {
		t.Fatalf("worker did not hold acceptance intent: %+v %v", claimed, claimErr)
	}
	_, e = o.Accept(ctx, ws, doc, user, s.Version, "a", 1, issue.Revision)
	guardCode(t, e, "workflow_operation_in_progress")
	rows, e := f.q.SeeyonListWorkflowOperations(ctx, db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	for _, row := range rows {
		if row.Kind == OperationAccept {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("duplicate acceptance minted %d intents", count)
	}
}
func TestReviewRecoveryDoesNotReviveOldGlobalGeneration(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	op := WorkflowOperation{Key: "old-global", WorkspaceID: ws, DocumentID: doc, Generation: s.Generation, PlanHash: s.PlanHash, Kind: OperationCreateParent}
	raw, _ := json.Marshal(op)
	_, e = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, Kind: op.Kind, Payload: raw})
	if e != nil {
		t.Fatal(e)
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET state='abandoned',attempts=10 WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3", ws, doc, op.Key)
	if e = f.q.SeeyonBumpWorkflowGeneration(ctx, db.SeeyonBumpWorkflowGenerationParams{WorkspaceID: ws, DocumentID: doc}); e != nil {
		t.Fatal(e)
	}
	after, e := o.RetryAbandoned(ctx, ws, doc, uid(f.user), s.Version)
	after = mustStatus(t, after, e)
	row, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || row.State != OperationAbandoned || row.Attempts != 10 || after.Version != s.Version {
		t.Fatalf("recovery revived revoked global authorization: %+v %+v %v", row, after, e)
	}
}
func TestReviewCompactionFailureDoesNotBlockPreparation(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	_, e := f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "compaction-poison", Kind: OperationStart, Payload: []byte(`{"request_context":"old context"}`)})
	if e != nil {
		t.Fatal(e)
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET state='completed',updated_at=now()-interval '31 days' WHERE workspace_id=$1 AND document_id=$2 AND operation_key='compaction-poison'", ws, doc)
	name := "workflow_compaction_" + strings.ReplaceAll(f.ws, "-", "")
	e = testutil.ExecDDL(ctx, f.Pool, fmt.Sprintf("CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $guard$BEGIN IF OLD.workspace_id='%s'::uuid AND NEW.payload IS DISTINCT FROM OLD.payload THEN RAISE EXCEPTION 'injected receipt compaction failure'; END IF; RETURN NEW; END$guard$", name, f.ws))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := testutil.ExecDDL(context.Background(), f.Pool, "DROP TRIGGER IF EXISTS "+name+" ON seeyon_workflow_operation"); e != nil {
			t.Error(e)
		}
		if e := testutil.ExecDDL(context.Background(), f.Pool, "DROP FUNCTION IF EXISTS "+name+"()"); e != nil {
			t.Error(e)
		}
	})
	if e = testutil.ExecDDL(ctx, f.Pool, "CREATE TRIGGER "+name+" BEFORE UPDATE ON seeyon_workflow_operation FOR EACH ROW EXECUTE FUNCTION "+name+"()"); e != nil {
		t.Fatal(e)
	}
	if e = f.q.SeeyonCompactOldWorkflowOperationReceipts(ctx); e == nil {
		t.Fatal("fault injection did not reach a real PostgreSQL error")
	}
	claimed, e := o.prepare(ctx, ws, doc)
	if e != nil || claimed == nil {
		t.Fatalf("maintenance failure prevented business preparation: %+v %v", claimed, e)
	}
}
func TestReviewTargetedWakeBypassesWorkspacePageBoundary(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	ws := uid(f.ws)
	if _, e := f.Pool.Exec(ctx, "INSERT INTO seeyon_workflow_execution(workspace_id,document_id,plan_hash,graph,confirmed_by) SELECT $1,gen_random_uuid(),'unchanged','{\"nodes\":[],\"edges\":[]}'::jsonb,$2 FROM generate_series(1,205)", ws, uid(f.user)); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		_, _ = f.Pool.Exec(context.Background(), "DELETE FROM seeyon_workflow_execution WHERE workspace_id=$1", ws)
	})
	var target pgtype.UUID
	if e := f.Pool.QueryRow(ctx, "SELECT document_id FROM seeyon_workflow_execution WHERE workspace_id=$1 ORDER BY document_id DESC LIMIT 1", ws).Scan(&target); e != nil {
		t.Fatal(e)
	}
	first, _, e := workflowExecutionPage(ctx, f.q, ws, pgtype.UUID{})
	if e != nil {
		t.Fatal(e)
	}
	for _, row := range first {
		if row.DocumentID == target {
			t.Fatal("fixture target was on the first page")
		}
	}
	rows, e := workflowCommandExecutions(ctx, f.q, workflowWake{Workspace: f.ws, Document: str(target)}, newWorkspaceCursorCache())
	if e != nil || len(rows) != 1 || rows[0].DocumentID != target {
		t.Fatalf("command wake missed document beyond page: %+v %v", rows, e)
	}
}
func TestReviewWorkspaceCursorCacheIsBoundedAndExpires(t *testing.T) {
	cache := newWorkspaceCursorCache()
	now := time.Unix(100, 0)
	cursor := uid("00000000-0000-0000-0000-000000000001")
	for i := 0; i < maxWorkspaceCursors+5; i++ {
		cache.advance(fmt.Sprint(i), cursor, now.Add(time.Duration(i)*time.Millisecond))
	}
	if len(cache.entries) > maxWorkspaceCursors {
		t.Fatal("workspace cursor cache grew without bound")
	}
	cache.prune(now.Add(workspaceCursorTTL + time.Minute))
	if len(cache.entries) != 0 {
		t.Fatal("inactive workspaces retained cursors")
	}
	cache.advance("done", cursor, now)
	cache.advance("done", uid("00000000-0000-0000-0000-000000000000"), now)
	if len(cache.entries) != 0 {
		t.Fatal("completed workspace page retained zero cursor")
	}
}
func TestReviewTerminalNodeReasonSurvivesSameEpochLateAccept(t *testing.T) {
	for _, state := range []string{NodeAccepted, NodeRetired, NodeReleased} {
		t.Run(state, func(t *testing.T) {
			f, o, id, _ := confirmedFixture(t)
			ctx := context.Background()
			ws, doc := uid(f.ws), uid(id)
			op := WorkflowOperation{Key: "same-epoch-accept", WorkspaceID: ws, DocumentID: doc, NodeID: "a", Round: 1, DispatchEpoch: 1, Kind: OperationAccept}
			raw, _ := json.Marshal(op)
			_, e := f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, NodeID: "a", Round: 1, Kind: op.Kind, Payload: raw})
			if e != nil {
				t.Fatal(e)
			}
			claimed, e := f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
			if e != nil {
				t.Fatal(e)
			}
			n, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "a"})
			if e != nil {
				t.Fatal(e)
			}
			n.State = state
			n.Reason = "preserve_terminal"
			if e = putNode(ctx, f.q, n); e != nil {
				t.Fatal(e)
			}
			if e = o.finish(ctx, claimed, op, WorkflowOperationResult{IssueID: n.IssueID}, nil); e != nil {
				t.Fatal(e)
			}
			current, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "a"})
			if e != nil || current.State != state || current.Reason != "preserve_terminal" {
				t.Fatalf("late accept rewrote terminal node: %+v %v", current, e)
			}
		})
	}
}

func TestReviewCompletedExecutionIgnoresLateGlobalFailure(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	op := WorkflowOperation{Key: "late-parent", WorkspaceID: ws, DocumentID: doc, Generation: s.Generation, PlanHash: s.PlanHash, Kind: OperationCreateParent}
	raw, _ := json.Marshal(op)
	_, e = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, Kind: op.Kind, Payload: raw})
	if e != nil {
		t.Fatal(e)
	}
	claimed, e := f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.q.SeeyonSetWorkflowExecutionState(ctx, db.SeeyonSetWorkflowExecutionStateParams{WorkspaceID: ws, DocumentID: doc, State: ExecutionCompleted}); e != nil {
		t.Fatal(e)
	}
	if e = o.finish(ctx, claimed, op, WorkflowOperationResult{}, errors.New("late lost response")); e != nil {
		t.Fatal(e)
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.State != ExecutionCompleted || s.Blocker != "" {
		t.Fatalf("late global callback damaged completed execution: %+v", s)
	}
	row, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || row.State != OperationSuperseded {
		t.Fatalf("late global callback was not superseded: %+v %v", row, e)
	}
}
func TestReviewAcceptanceRevisionConflictSupersedesAndAllowsFreshReview(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "in_review")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	issue, e := f.q.GetIssue(ctx, uid(g.Nodes[0].IssueID))
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Accept(ctx, ws, doc, user, s.Version, "a", 1, issue.Revision)
	s = mustStatus(t, s, e)
	claimed, e := o.prepare(ctx, ws, doc)
	if e != nil || claimed == nil || claimed.Kind != OperationAccept {
		t.Fatalf("accept was not claimed: %+v %v", claimed, e)
	}
	var op WorkflowOperation
	if e = json.Unmarshal(claimed.Payload, &op); e != nil {
		t.Fatal(e)
	}
	calls := 0
	result, executeErr := ExecuteNativeIssueOperation(ctx, f.q, op, func(context.Context, WorkflowOperation, string, string, any, string) (json.RawMessage, error) {
		calls++
		f.Exec(t, "UPDATE issue SET title=title||' changed',revision=revision+1 WHERE id=$1", issue.ID)
		return nil, Fail(409, "revision_conflict")
	})
	if calls != 1 {
		t.Fatal("fixture did not edit between native read and PATCH")
	}
	if e = o.finish(ctx, *claimed, op, result, executeErr); e != nil {
		t.Fatal(e)
	}
	receipt, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || receipt.State != OperationSuperseded || receipt.Error != "workflow_acceptance_stale" || receipt.Attempts != 1 {
		t.Fatalf("expired acceptance will be replayed: %+v %v", receipt, e)
	}
	fresh, e := f.q.GetIssue(ctx, issue.ID)
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Accept(ctx, ws, doc, user, s.Version, "a", 1, fresh.Revision)
	s = mustStatus(t, s, e)
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State != NodeAccepted {
		t.Fatal("expired intent blocked fresh acceptance")
	}
}

func TestReviewAcceptDoesNotTreatOtherFailuresAsExpiredApproval(t *testing.T) {
	for _, refusal := range []*Failure{{Status: 409, ErrorCode: "workflow_issue_binding_conflict"}, {Status: 500, ErrorCode: "revision_conflict"}} {
		t.Run(fmt.Sprintf("%d/%s", refusal.Status, refusal.ErrorCode), func(t *testing.T) {
			f, o, id, g := confirmedFixture(t)
			ctx := context.Background()
			ws, doc, user := uid(f.ws), uid(id), uid(f.user)
			s, e := o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, e)
			setWorkflowIssueState(t, f, g, "a", "in_review")
			s, e = o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, e)
			issue, e := f.q.GetIssue(ctx, uid(g.Nodes[0].IssueID))
			if e != nil {
				t.Fatal(e)
			}
			s, e = o.Accept(ctx, ws, doc, user, s.Version, "a", 1, issue.Revision)
			s = mustStatus(t, s, e)
			claimed, e := o.prepare(ctx, ws, doc)
			if e != nil || claimed == nil {
				t.Fatal(e)
			}
			var op WorkflowOperation
			if e = json.Unmarshal(claimed.Payload, &op); e != nil {
				t.Fatal(e)
			}
			result, executeErr := ExecuteNativeIssueOperation(ctx, f.q, op, func(context.Context, WorkflowOperation, string, string, any, string) (json.RawMessage, error) {
				return nil, refusal
			})
			if executeErr != refusal {
				t.Fatalf("unverified acceptance error was reclassified: %v", executeErr)
			}
			if e = o.finish(ctx, *claimed, op, result, executeErr); e != nil {
				t.Fatal(e)
			}
			receipt, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
			if e != nil || receipt.State != OperationFailed || receipt.Error != refusal.ErrorCode {
				t.Fatalf("unrelated failure bypassed retry policy: %+v %v", receipt, e)
			}
		})
	}
}
