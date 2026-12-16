package workflows

import (
	"context"
	"encoding/json"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"testing"
	"time"
)

func TestWorkflowAuthorizationEventsAdvanceDispatchEpoch(t *testing.T) {
	for _, tc := range []struct {
		from  string
		event NodeEventKind
	}{{NodeBlocked, NodeRetryRound}, {NodeWaiting, NodeTakeoverRequested}, {NodeRunning, NodeRetire}, {NodeReview, NodeRework}, {NodeRetired, NodeReintroduce}, {NodeAccepted, NodeIssueDeleted}} {
		n, e := NextNode(db.SeeyonWorkflowNode{State: tc.from, Round: 4, DispatchEpoch: 7}, Node{}, NodeEvent{Kind: tc.event})
		if e != nil || n.DispatchEpoch != 8 {
			t.Fatalf("%s failed to revoke prior dispatch: %+v %v", tc.event, n, e)
		}
	}
	n, e := NextNode(db.SeeyonWorkflowNode{State: NodeBlocked, DispatchEpoch: 7}, Node{}, NodeEvent{Kind: NodeTakeoverRetry})
	if e != nil || n.DispatchEpoch != 7 {
		t.Fatal("receipt retry silently invented another dispatch authorization")
	}
}
func TestWorkflowOldSameRoundOperationCannotMutateNewDispatch(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	rows, e := f.q.SeeyonListWorkflowOperations(ctx, db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	var old WorkflowOperation
	var oldReceipt db.SeeyonWorkflowOperation
	for _, row := range rows {
		if row.Kind == OperationStart && row.NodeID == "a" {
			oldReceipt = row
			if e = json.Unmarshal(row.Payload, &old); e != nil {
				t.Fatal(e)
			}
		}
	}
	if old.DispatchEpoch != 1 {
		t.Fatalf("initial dispatch has no persisted epoch: %+v", old)
	}
	setWorkflowIssueState(t, f, g, "a", "cancelled")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Retry(ctx, ws, doc, user, s.Version, "a")
	s = mustStatus(t, s, e)
	if n := nodeState(t, s, "a"); n.Round != 1 || n.DispatchEpoch != 2 {
		t.Fatalf("same-round retry did not change authorization: %+v", n)
	}
	calls := 0
	call := func(c context.Context, _ WorkflowOperation, _, _ string, body any, _ string) (json.RawMessage, error) {
		calls++
		status := body.(map[string]any)["status"].(string)
		_, err := f.q.UpdateIssueStatus(c, db.UpdateIssueStatusParams{WorkspaceID: ws, ID: old.IssueID, Status: status})
		return json.RawMessage(`{}`), err
	}
	_, e = ExecuteNativeIssueOperation(ctx, f.q, old, call)
	guardCode(t, e, "workflow_stale_dispatch")
	if calls != 0 {
		t.Fatal("old dispatch reached native mutation")
	}
	claimed, e := o.prepare(ctx, ws, doc)
	if e != nil || claimed == nil {
		t.Fatalf("new dispatch not prepared: %v", e)
	}
	var current WorkflowOperation
	if e = json.Unmarshal(claimed.Payload, &current); e != nil {
		t.Fatal(e)
	}
	if current.NodeID != "a" || current.DispatchEpoch != 2 || current.Key == old.Key {
		t.Fatalf("new dispatch reused old grant: %+v", current)
	}
	result, e := ExecuteNativeIssueOperation(ctx, f.q, current, call)
	if e != nil {
		t.Fatal(e)
	}
	if e = o.finish(ctx, *claimed, current, result, nil); e != nil {
		t.Fatal(e)
	}
	if _, e = ExecuteNativeIssueOperation(ctx, f.q, current, call); e != nil {
		t.Fatal(e)
	}
	if calls != 1 {
		t.Fatalf("lost receipt replay repeated native side effect: %d", calls)
	}
	if e = o.finish(ctx, oldReceipt, old, WorkflowOperationResult{IssueID: old.IssueID}, nil); e != nil {
		t.Fatal(e)
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if n := nodeState(t, s, "a"); n.State != NodeRunning || n.DispatchEpoch != 2 {
		t.Fatalf("old callback replaced current dispatch: %+v", n)
	}
}
func TestWorkflowCreationBindingUsesDispatchEpochCAS(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	n, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "b"})
	if e != nil {
		t.Fatal(e)
	}
	n.IssueID = uid("")
	n.DispatchEpoch = 2
	if e = putNode(ctx, f.q, n); e != nil {
		t.Fatal(e)
	}
	issueID := f.Issue(t, "late created issue", testutil.Cols{"status": "backlog"})
	issue, e := f.q.GetIssue(ctx, uid(issueID))
	if e != nil {
		t.Fatal(e)
	}
	old := WorkflowOperation{WorkspaceID: ws, DocumentID: doc, NodeID: "b", Round: 1, DispatchEpoch: 1, Kind: OperationCreate}
	_, e = CaptureManagedIssue(WithManagedOperation(ctx, old), f.q, issue)
	guardCode(t, e, "workflow_stale_dispatch")
	unbound, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "b"})
	if e != nil || unbound.IssueID.Valid {
		t.Fatal("stale creation stole a new dispatch's binding")
	}
	current := old
	current.DispatchEpoch = 2
	for i := 0; i < 2; i++ {
		if _, e = CaptureManagedIssue(WithManagedOperation(ctx, current), f.q, issue); e != nil {
			t.Fatal(e)
		}
	}
	bound, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "b"})
	if e != nil || bound.IssueID != issue.ID || bound.DispatchEpoch != 2 {
		t.Fatal("current creation receipt did not bind idempotently")
	}
	_ = o
}
func TestWorkflowLateGlobalIntentUsesExecutionGenerationFence(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	d, e := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.q.SeeyonBumpWorkflowGeneration(ctx, db.SeeyonBumpWorkflowGenerationParams{WorkspaceID: ws, DocumentID: doc}); e != nil {
		t.Fatal(e)
	}
	calls := 0
	call := func(context.Context, WorkflowOperation, string, string, any, string) (json.RawMessage, error) {
		calls++
		return json.RawMessage(`{}`), nil
	}
	old := WorkflowOperation{WorkspaceID: ws, DocumentID: doc, Generation: 1, Kind: OperationCreateParent}
	_, e = ExecuteNativeIssueOperation(ctx, f.q, old, call)
	guardCode(t, e, "workflow_stale_dispatch")
	if calls != 0 {
		t.Fatal("old global intent reached native side effect")
	}
	current := old
	current.Generation = 2
	result, e := ExecuteNativeIssueOperation(ctx, f.q, current, call)
	if e != nil || result.IssueID != d.IssueID || calls != 0 {
		t.Fatal("current parent receipt was not reused")
	}
	parent, e := f.q.GetIssue(ctx, d.IssueID)
	if e != nil {
		t.Fatal(e)
	}
	tx, e := f.Pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	old.Kind = OperationReopenParent
	e = guardManagedParentUpdate(WithManagedOperation(ctx, old), f.q.WithTx(tx), parent, db.UpdateIssueParams{ID: parent.ID})
	guardCode(t, e, "workflow_stale_dispatch")
	_ = o
}
func TestWorkflowStaleWorkingFinishIsSupersededWithoutChangingNode(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	claimed, e := o.prepare(ctx, ws, doc)
	if e != nil || claimed == nil {
		t.Fatal("initial intent missing")
	}
	var intent WorkflowOperation
	if e = json.Unmarshal(claimed.Payload, &intent); e != nil {
		t.Fatal(e)
	}
	n, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: intent.NodeID})
	if e != nil {
		t.Fatal(e)
	}
	n.DispatchEpoch++
	if e = putNode(ctx, f.q, n); e != nil {
		t.Fatal(e)
	}
	if e = o.finish(ctx, *claimed, intent, WorkflowOperationResult{IssueID: n.IssueID}, nil); e != nil {
		t.Fatal(e)
	}
	receipt, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: intent.Key})
	if e != nil || receipt.State != OperationSuperseded || receipt.Error != "workflow_stale_dispatch" {
		t.Fatalf("stale result not durably superseded: %+v %v", receipt, e)
	}
	current, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: n.NodeID})
	if e != nil || current.State != NodeReady || current.DispatchEpoch != 2 {
		t.Fatal("stale finish changed current node")
	}
}
func TestWorkflowDeletedAcceptedBindingRevokesLateCreateReceipt(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	setWorkflowIssueState(t, f, g, "a", "done")
	n, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "a"})
	if e != nil {
		t.Fatal(e)
	}
	issue, e := f.q.GetIssue(ctx, n.IssueID)
	if e != nil {
		t.Fatal(e)
	}
	n.State = NodeAccepted
	n.AcceptedIssueRevision = issue.Revision
	if e = putNode(ctx, f.q, n); e != nil {
		t.Fatal(e)
	}
	op := WorkflowOperation{Key: "late-create-after-delete", WorkspaceID: ws, DocumentID: doc, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch, Kind: OperationCreate}
	raw, _ := json.Marshal(op)
	_, e = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, NodeID: n.NodeID, Round: n.Round, Kind: op.Kind, Payload: raw})
	if e != nil {
		t.Fatal(e)
	}
	claimed, e := f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil {
		t.Fatal(e)
	}
	if e = IssueDeleted(ctx, f.q, issue); e != nil {
		t.Fatal(e)
	}
	if e = o.finish(ctx, claimed, op, WorkflowOperationResult{IssueID: issue.ID}, nil); e != nil {
		t.Fatal(e)
	}
	current, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: n.NodeID})
	if e != nil {
		t.Fatal(e)
	}
	if current.IssueID.Valid || current.DispatchEpoch != n.DispatchEpoch+1 || current.Round != n.Round || current.AcceptedIssueRevision != issue.Revision || current.State != NodeAccepted {
		t.Fatalf("late receipt revived binding or erased completion evidence: %+v", current)
	}
	receipt, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || receipt.State != OperationSuperseded {
		t.Fatal("late deleted binding receipt was not superseded")
	}
}
func TestWorkflowNodeDispatchChangePreservesPendingGlobalReopen(t *testing.T) {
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
	d, e := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: ws, ID: d.IssueID, Status: "done"}); e != nil {
		t.Fatal(e)
	}
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Rework(ctx, ws, doc, user, s.Version, "a", "restart accepted work")
	s = mustStatus(t, s, e)
	generation := s.Generation
	beforeEpoch := nodeState(t, s, "b").DispatchEpoch
	rows, e := f.q.SeeyonListWorkflowOperations(ctx, db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	var reopen WorkflowOperation
	for _, row := range rows {
		if row.Kind == OperationReopenParent {
			if e = json.Unmarshal(row.Payload, &reopen); e != nil {
				t.Fatal(e)
			}
		}
	}
	if reopen.Generation != generation {
		t.Fatal("parent reopen lacks current generation")
	}
	s, e = o.Takeover(ctx, ws, doc, user, s.Version, "b")
	s = mustStatus(t, s, e)
	if s.Generation != generation || nodeState(t, s, "b").DispatchEpoch != beforeEpoch+1 {
		t.Fatal("node authorization change revoked unrelated global operation")
	}
	if e = validateOperationDispatch(ctx, f.q, reopen); e != nil {
		t.Fatalf("pending global reopen became stale after node takeover: %v", e)
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	parent, e := f.q.GetIssue(ctx, d.IssueID)
	if e != nil {
		t.Fatal(e)
	}
	if parent.Status != "todo" || s.State != ExecutionActive || nodeState(t, s, "b").State != NodeReleased {
		t.Fatalf("node takeover stranded global reopen: %+v", s)
	}
}

func TestWorkflowReviewReceiptDistinguishesSameRoundDispatch(t *testing.T) {
	op := WorkflowOperation{DocumentID: uid("00000000-0000-0000-0000-000000000001"), NodeID: "a", Round: 3, DispatchEpoch: 1}
	original := ReviewWakeupMarker(op)
	if original != "[seeyon-workflow-review:00000000-0000-0000-0000-000000000001:a:3]" {
		t.Fatal("upgrade changed the existing durable first-dispatch receipt")
	}
	op.DispatchEpoch = 2
	next := ReviewWakeupMarker(op)
	if next == original || ReviewWakeupMarker(op) != next {
		t.Fatal("new dispatch reused old receipt or replay was unstable")
	}
}
func TestWorkflowCreationCASRechecksEpochAfterWaitingForRevocation(t *testing.T) {
	f, _, id, _ := confirmedFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, doc := uid(f.ws), uid(id)
	n, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "b"})
	if e != nil {
		t.Fatal(e)
	}
	n.IssueID = uid("")
	if e = putNode(ctx, f.q, n); e != nil {
		t.Fatal(e)
	}
	candidate, e := f.q.GetIssue(ctx, uid(f.Issue(t, "late concurrent create", testutil.Cols{"status": "backlog"})))
	if e != nil {
		t.Fatal(e)
	}
	revocation, e := f.Pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer revocation.Rollback(context.Background())
	q := f.q.WithTx(revocation)
	var blocker int32
	if e = revocation.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&blocker); e != nil {
		t.Fatal(e)
	}
	n.DispatchEpoch++
	if e = putNode(ctx, q, n); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() {
		_, err := CaptureManagedIssue(WithManagedOperation(ctx, WorkflowOperation{DocumentID: doc, NodeID: "b", Round: 1, DispatchEpoch: 1, Kind: OperationCreate}), f.q, candidate)
		done <- err
	}()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if e = f.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity a WHERE $1::integer=ANY(pg_blocking_pids(a.pid)))", blocker).Scan(&waiting); e != nil {
			t.Fatal(e)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("creation bypassed held revocation: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	if e = revocation.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case err := <-done:
		guardCode(t, err, "workflow_stale_dispatch")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	current, e := f.q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "b"})
	if e != nil || current.IssueID.Valid || current.DispatchEpoch != 2 {
		t.Fatal("stale CAS bound an Issue after concurrent authorization change")
	}
}
