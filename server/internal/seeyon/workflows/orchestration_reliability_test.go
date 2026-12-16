package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"strings"
	"testing"
	"time"
)

type workflowExecutorFunc func(context.Context, WorkflowOperation) (WorkflowOperationResult, error)

func (f workflowExecutorFunc) ExecuteWorkflowOperation(c context.Context, o WorkflowOperation) (WorkflowOperationResult, error) {
	return f(c, o)
}
func confirmedFixture(t *testing.T) (*apiFixture, *Orchestrator, string, Graph) {
	t.Helper()
	f, o, id, g, _ := setupOrchestration(t)
	s, e := o.Status(context.Background(), uid(f.ws), uid(id))
	s = mustStatus(t, s, e)
	_, e = o.Confirm(context.Background(), uid(f.ws), uid(id), uid(f.user), s.PlanHash, false)
	if e != nil {
		t.Fatal(e)
	}
	return f, o, id, g
}
func TestWorkflowCommandsKeepWorkerVersionAndRetryRound(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.Version != 1 {
		t.Fatalf("worker changed command version to %d", s.Version)
	}
	setWorkflowIssueState(t, f, g, "a", "cancelled")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State != NodeBlocked {
		t.Fatal("cancelled issue not blocked")
	}
	s, e = o.Retry(ctx, ws, doc, user, s.Version, "a")
	s = mustStatus(t, s, e)
	if n := nodeState(t, s, "a"); n.Round != 1 || n.State != NodeReady {
		t.Fatalf("retry changed round: %+v", n)
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if n := nodeState(t, s, "a"); n.State != NodeRunning || n.Round != 1 {
		t.Fatalf("retry did not dispatch: %+v", n)
	}
	s, e = o.Takeover(ctx, ws, doc, user, s.Version, "b")
	s = mustStatus(t, s, e)
	if nodeState(t, s, "b").Reason != "workflow_takeover_pending" {
		t.Fatal("takeover must protect pending native reassignment")
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "b").State != NodeReleased {
		t.Fatal("takeover failed")
	}
	version := s.Version
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.Version != version || nodeState(t, s, "b").State != NodeReleased {
		t.Fatal("worker changed released node or command version")
	}
}
func TestWorkflowFinishValidationDurablyRecordsFailure(t *testing.T) {
	for _, kind := range []string{"create", "accept"} {
		t.Run(kind, func(t *testing.T) {
			f, o, id, g := confirmedFixture(t)
			ctx := context.Background()
			ws, doc := uid(f.ws), uid(id)
			status, err := o.Status(ctx, ws, doc)
			if err != nil {
				t.Fatal(err)
			}
			op := WorkflowOperation{DispatchEpoch: 1, PlanHash: status.PlanHash, Key: "validation:" + kind, WorkspaceID: ws, DocumentID: doc, NodeID: "a", Round: 1, Kind: kind, IssueID: uid(g.Nodes[0].IssueID)}
			raw, _ := json.Marshal(op)
			_, err = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, NodeID: "a", Round: 1, Kind: kind, Payload: raw})
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
			if err != nil {
				t.Fatal(err)
			}
			result := WorkflowOperationResult{IssueID: uid(g.Nodes[1].IssueID)}
			if kind == "accept" {
				result.IssueID = op.IssueID
			}
			if err = o.finish(ctx, claimed, op, result, nil); err != nil {
				t.Fatal(err)
			}
			row, err := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
			if err != nil {
				t.Fatal(err)
			}
			want := "failed"
			if kind == "accept" {
				want = "superseded"
			}
			if row.State != want || row.Error == "" {
				t.Fatalf("validation receipt lost: %+v", row)
			}
			status, err = o.Status(ctx, ws, doc)
			if err != nil {
				t.Fatal(err)
			}
			if status.Blocker != row.Error {
				t.Fatalf("persisted validation error invisible to caller: %+v", status)
			}
		})
	}
}
func TestWorkflowFinishSurvivesExecutorContextCancellation(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	base := o.Executor
	o.Executor = workflowExecutorFunc(func(c context.Context, op WorkflowOperation) (WorkflowOperationResult, error) {
		r, e := base.ExecuteWorkflowOperation(c, op)
		cancel()
		return r, e
	})
	_, err := o.Reconcile(ctx, uid(f.ws), uid(id))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled caller: %v", err)
	}
	s, e := o.Status(context.Background(), uid(f.ws), uid(id))
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State != NodeRunning {
		t.Fatalf("committed result lost after cancellation: %+v", s)
	}
}
func TestWorkflowReworkPreservesParallelPendingOperations(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	s, e := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "b", "in_review")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	op := WorkflowOperation{DispatchEpoch: 1, Key: "parallel-c", WorkspaceID: ws, DocumentID: doc, NodeID: "c", Round: 1, Kind: "review_notify", PlanHash: s.PlanHash}
	raw, _ := json.Marshal(op)
	_, e = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, NodeID: "c", Round: 1, Kind: op.Kind, Payload: raw})
	if e != nil {
		t.Fatal(e)
	}
	_, e = o.Rework(ctx, ws, doc, uid(f.user), s.Version, "b", "correct only branch b")
	if e != nil {
		t.Fatal(e)
	}
	row, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || row.State != "pending" {
		t.Fatalf("unrelated pending operation invalidated: %+v %v", row, e)
	}
}
func TestWorkflowPrepareTwentyNodesFiveRounds(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	d, e := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
	if e != nil {
		t.Fatal(e)
	}
	g.Edges = nil
	def := g.Nodes[0]
	g.Nodes = nil
	for i := 0; i < 20; i++ {
		n := def
		n.ID = fmt.Sprintf("scale-%02d", i)
		n.IssueID = f.Issue(t, "Scale "+n.ID, testutil.Cols{"parent_issue_id": str(d.IssueID), "assignee_type": "member", "assignee_id": f.user, "status": "backlog"})
		g.Nodes = append(g.Nodes, n)
	}
	raw, _ := json.Marshal(g)
	hash := SemanticPlanHash(d.ProjectID, g)
	if _, e = f.Pool.Exec(ctx, "UPDATE seeyon_workflow_revision SET graph=$3 WHERE document_id=$1 AND revision=$2", doc, d.ActiveRevision.Int32, raw); e != nil {
		t.Fatal(e)
	}
	if _, e = f.Pool.Exec(ctx, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", doc, raw); e != nil {
		t.Fatal(e)
	}
	if _, e = f.Pool.Exec(ctx, "UPDATE seeyon_workflow_execution SET graph=$3,plan_hash=$4 WHERE workspace_id=$1 AND document_id=$2", ws, doc, raw, hash); e != nil {
		t.Fatal(e)
	}
	if _, e = f.Pool.Exec(ctx, "DELETE FROM seeyon_workflow_node WHERE workspace_id=$1 AND document_id=$2", ws, doc); e != nil {
		t.Fatal(e)
	}
	for _, n := range g.Nodes {
		if e = putNode(ctx, f.q, db.SeeyonWorkflowNode{WorkspaceID: ws, DocumentID: doc, NodeID: n.ID, Round: 6, IssueID: uid(n.IssueID), State: NodeReady}); e != nil {
			t.Fatal(e)
		}
	}
	// Seed historical durable receipts at their realistic maximum context size;
	// the production metadata query must not return these payloads.
	large := strings.Repeat("x", 64*1024)
	start := time.Now()
	for round := int32(1); round <= 5; round++ {
		for i := 0; i < 20; i++ {
			key := fmt.Sprintf("scale:%d:%d", round, i)
			payload, _ := json.Marshal(map[string]any{"plan_hash": "historical", "request_context": large, "node": map[string]any{"description": large}})
			_, e := f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: key, NodeID: fmt.Sprintf("scale-%02d", i), Round: round, Kind: "start", Payload: payload})
			if e != nil {
				t.Fatal(e)
			}
			if e = f.q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: key, Result: []byte("{}")}); e != nil {
				t.Fatal(e)
			}
		}
	}
	seed := time.Since(start)
	fullStart := time.Now()
	historical, err := f.q.SeeyonListWorkflowOperations(ctx, db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: doc})
	if err != nil {
		t.Fatal(err)
	}
	historicalBytes := 0
	for _, op := range historical {
		historicalBytes += len(op.Payload)
	}
	fullRead := time.Since(fullStart)
	start = time.Now()
	for i := 0; i < 5; i++ {
		_, e := o.prepare(ctx, ws, doc)
		if e != nil {
			t.Fatal(e)
		}
	}
	metadata, e := f.q.SeeyonListWorkflowOperationMetadata(ctx, db.SeeyonListWorkflowOperationMetadataParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	encoded, _ := json.Marshal(metadata)
	if len(encoded) > 100000 {
		t.Fatalf("metadata unexpectedly contains full payload: %d bytes", len(encoded))
	}
	t.Logf("100 historical receipts (20 nodes x5 rounds), seed=%s; historical payload=%d bytes full-read=%s; five prepare passes=%s; metadata=%d bytes", seed, historicalBytes, fullRead, time.Since(start), len(encoded))
}
func TestWorkflowLatestRunIgnoresUnrelatedDiscussion(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	rt := f.Runtime(t, "lineage runtime")
	agent := f.Agent(t, "lineage agent", rt)
	root := f.Task(t, agent, testutil.Cols{"workspace_id": f.ws, "runtime_id": rt, "issue_id": g.Nodes[0].IssueID, "status": "completed"})
	discussion := f.Task(t, agent, testutil.Cols{"workspace_id": f.ws, "runtime_id": rt, "issue_id": g.Nodes[0].IssueID, "status": "failed"})
	retry := f.Task(t, agent, testutil.Cols{"workspace_id": f.ws, "runtime_id": rt, "issue_id": g.Nodes[0].IssueID, "status": "completed", "retry_of_task_id": root})
	for _, task := range []string{root, discussion, retry} {
		if e := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(task), WorkspaceID: ws, DocumentID: doc, NodeID: "a", Round: 1, DispatchEpoch: 1}); e != nil {
			t.Fatal(e)
		}
	}
	row, e := o.Q.SeeyonLatestWorkflowNodeRun(ctx, db.SeeyonLatestWorkflowNodeRunParams{WorkspaceID: ws, DocumentID: doc, NodeID: "a", Round: 1, DispatchEpoch: 1, PrimaryRunID: uid(root)})
	if e != nil || row.ID != uid(retry) {
		t.Fatalf("lineage selection=%s err=%v", str(row.ID), e)
	}
	if _, e = f.Pool.Exec(ctx, "UPDATE agent_task_queue SET status='completed',created_at=now()+interval '1 hour' WHERE id=$1", uid(discussion)); e != nil {
		t.Fatal(e)
	}
	row, e = o.Q.SeeyonLatestWorkflowNodeRun(ctx, db.SeeyonLatestWorkflowNodeRunParams{WorkspaceID: ws, DocumentID: doc, NodeID: "a", Round: 1, DispatchEpoch: 1, PrimaryRunID: uid(root)})
	if e != nil || row.ID != uid(retry) {
		t.Fatal("new unrelated completed discussion replaced primary result")
	}
}
func TestWorkflowTakeoverWithoutIssueRejected(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	if _, e := f.Pool.Exec(ctx, "UPDATE seeyon_workflow_node SET issue_id=NULL WHERE workspace_id=$1 AND document_id=$2 AND node_id='a'", ws, doc); e != nil {
		t.Fatal(e)
	}
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	for _, a := range nodeState(t, s, "a").AllowedActions {
		if a == "takeover" {
			t.Fatal("offered takeover without Issue")
		}
	}
	_, e = o.Takeover(ctx, ws, doc, uid(f.user), s.Version, "a")
	var failure *Failure
	if !errors.As(e, &failure) || failure.ErrorCode != "workflow_issue_missing" {
		t.Fatalf("unexpected missing issue takeover: %v", e)
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State != NodeWaiting || s.Version != 1 {
		t.Fatal("rejected command changed execution")
	}
}
func TestWorkflowRetryExhaustionAndReceiptCompaction(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	op := WorkflowOperation{Generation: 1, Key: "failing", WorkspaceID: ws, DocumentID: doc, Kind: "create_parent"}
	raw, _ := json.Marshal(op)
	_, e := o.Q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, Payload: raw})
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 10; i++ {
		claimed, e := o.Q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
		if e != nil {
			t.Fatal(e)
		}
		if e = o.finish(ctx, claimed, op, WorkflowOperationResult{}, errors.New("transient")); e != nil {
			t.Fatal(e)
		}
		if _, e = f.Pool.Exec(ctx, "UPDATE seeyon_workflow_operation SET lease_until=NULL WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3", ws, doc, op.Key); e != nil {
			t.Fatal(e)
		}
	}
	receipt, e := o.Q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || receipt.State != "abandoned" || receipt.Attempts != 10 {
		t.Fatalf("unbounded retries: %+v %v", receipt, e)
	}
	payload := []byte(`{"request_context":"sensitive old context","workflow_description":"large context","node":{"description":"large body"},"plan_hash":"stable"}`)
	_, e = o.Q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "old-receipt", Payload: payload})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Pool.Exec(ctx, "UPDATE seeyon_workflow_operation SET state='completed',result='{\"issue_id\":\"durable-receipt\"}',updated_at=now()-interval '31 days' WHERE workspace_id=$1 AND document_id=$2 AND operation_key='old-receipt'", ws, doc); e != nil {
		t.Fatal(e)
	}
	if e = o.Q.SeeyonCompactOldWorkflowOperationReceipts(ctx); e != nil {
		t.Fatal(e)
	}
	receipt, e = o.Q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "old-receipt"})
	if e != nil || strings.Contains(string(receipt.Payload), "context") || !strings.Contains(string(receipt.Result), "durable-receipt") || receipt.State != "completed" {
		t.Fatalf("compaction destroyed receipt: %+v %v", receipt, e)
	}
}
func TestLegacyMissingWorkflowParentRequiresReconfirmationBeforeNewGeneration(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	d, e := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
	if e != nil {
		t.Fatal(e)
	}
	parent, e := f.q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: ws, ID: d.IssueID})
	if e != nil {
		t.Fatal(e)
	}
	// Simulate historical parent loss; current deletion guards reject active executions.
	if e = ParentIssueDeleted(ctx, f.q, ws, parent.ID); e != nil {
		t.Fatal(e)
	}
	f.Exec(t, "UPDATE issue SET parent_issue_id=NULL WHERE workspace_id=$1 AND parent_issue_id=$2", ws, parent.ID)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.State != ExecutionPaused || s.Blocker != "workflow_parent_missing" {
		t.Fatalf("parent deletion silently stalled: %+v", s)
	}
	if _, e = o.Pause(ctx, ws, doc, user, s.Version, false); e == nil {
		t.Fatal("resumed execution without replacement plan confirmation")
	}
	gen := s.Generation
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	s = mustStatus(t, s, e)
	if s.State != ExecutionPaused || s.Generation <= gen || s.Blocker != "" {
		t.Fatalf("reconfirmation did not preserve explicit pause/reset generation: %+v", s)
	}
	for _, n := range s.Nodes {
		if n.Round != 2 || n.State != NodeWaiting {
			t.Fatalf("deleted parent leaves stale child round: %+v", n)
		}
	}
	s, e = o.Pause(ctx, ws, doc, user, s.Version, false)
	s = mustStatus(t, s, e)
	claimed, e := o.prepare(ctx, ws, doc)
	if e != nil {
		t.Fatal(e)
	}
	if claimed == nil {
		t.Fatal("replacement parent intent missing")
	}
	var op WorkflowOperation
	if e = json.Unmarshal(claimed.Payload, &op); e != nil {
		t.Fatal(e)
	}
	if op.Kind != "create_parent" || !strings.Contains(op.Key, fmt.Sprintf(":%d:", s.Generation)) {
		t.Fatalf("replacement reused historical receipt: %+v", op)
	}
}
func TestNativeWorkflowTakeoverReassignsHumanWithoutStartingAgent(t *testing.T) {
	f, _, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	rt := f.Runtime(t, "takeover runtime")
	agent := f.Agent(t, "takeover agent", rt)
	f.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", uid(g.Nodes[0].IssueID), uid(agent))
	f.Exec(t, "UPDATE seeyon_workflow_document SET project_id=NULL WHERE id=$1", doc)
	op := WorkflowOperation{NodeID: "a", Round: 1, DispatchEpoch: 1, Generation: 1, WorkspaceID: ws, DocumentID: doc, IssueID: uid(g.Nodes[0].IssueID), OriginatorID: uid(f.user), Kind: "takeover"}
	calls := 0
	call := func(c context.Context, _ WorkflowOperation, method, path string, body any, action string) (json.RawMessage, error) {
		calls++
		fields := body.(map[string]any)
		if method != "PATCH" || action != "update" || fields["assignee_type"] != "member" || fields["assignee_id"] != f.user || fields["suppress_run"] != true {
			t.Fatalf("unsafe takeover request: %v %s %v", method, action, fields)
		}
		_, e := f.Pool.Exec(c, "UPDATE issue SET assignee_type='member',assignee_id=$2 WHERE id=$1", op.IssueID, op.OriginatorID)
		return json.RawMessage(`{}`), e
	}
	for i := 0; i < 2; i++ {
		if _, e := ExecuteNativeIssueOperation(ctx, f.q, op, call); e != nil {
			t.Fatal(e)
		}
	}
	if calls != 1 {
		t.Fatalf("lost response replay repeated takeover mutation: %d", calls)
	}
	var runs int
	if e := f.Pool.QueryRow(ctx, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", op.IssueID).Scan(&runs); e != nil {
		t.Fatal(e)
	}
	if runs != 0 {
		t.Fatal("takeover started the old agent")
	}
}
func TestWorkflowWorkerPagesBeyondTwoHundredUnchangedExecutions(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	ws := uid(f.ws)
	_, e := f.Pool.Exec(ctx, "INSERT INTO seeyon_workflow_execution(workspace_id,document_id,plan_hash,graph,confirmed_by) SELECT $1,gen_random_uuid(),'unchanged','{\"nodes\":[],\"edges\":[]}'::jsonb,$2 FROM generate_series(1,205)", ws, uid(f.user))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		_, _ = f.Pool.Exec(context.Background(), "DELETE FROM seeyon_workflow_execution WHERE workspace_id=$1", ws)
	})
	for _, scope := range []string{"global", "workspace"} {
		t.Run(scope, func(t *testing.T) {
			var cursor pgtype.UUID
			target := pgtype.UUID{}
			if scope == "workspace" {
				target = ws
			}
			seen := map[string]bool{}
			for i := 0; i < 3; i++ {
				rows, next, e := workflowExecutionPage(ctx, f.q, target, cursor)
				if e != nil {
					t.Fatal(e)
				}
				if len(rows) > 200 {
					t.Fatal("unbounded scan")
				}
				cursor = next
				for _, row := range rows {
					if row.WorkspaceID == ws {
						seen[str(row.DocumentID)] = true
					}
				}
			}
			if len(seen) != 205 {
				t.Fatalf("unchanged first page starved later executions: saw %d", len(seen))
			}
		})
	}
}
func TestWorkflowMalformedIntentIsAbandonedAndVisible(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	status, e := o.Status(ctx, ws, doc)
	status = mustStatus(t, status, e)
	raw, _ := json.Marshal(map[string]any{"key": 42, "dispatch_epoch": 1, "plan_hash": status.PlanHash})
	_, e = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "malformed", NodeID: "a", Round: 1, Kind: OperationStart, Payload: raw})
	if e != nil {
		t.Fatal(e)
	}
	status, e = o.Reconcile(ctx, ws, doc)
	status = mustStatus(t, status, e)
	receipt, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "malformed"})
	if e != nil {
		t.Fatal(e)
	}
	if receipt.State != OperationAbandoned || receipt.Attempts != 1 || status.Blocker != "workflow_operation_payload_invalid" {
		t.Fatalf("corrupt durable intent retried or hidden: %+v %+v", receipt, status)
	}
}
func TestWorkflowCommittedTimeoutReplaysDurableReceiptWithoutDuplicate(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ws, doc := uid(f.ws), uid(id)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := &recoveringWorkflowExecutor{f: f}
	o.Executor = workflowExecutorFunc(func(c context.Context, op WorkflowOperation) (WorkflowOperationResult, error) {
		r, e := first.ExecuteWorkflowOperation(c, op)
		if e != nil {
			return r, e
		}
		cancel()
		return r, context.Canceled
	})
	if _, e := o.Reconcile(ctx, ws, doc); !errors.Is(e, context.Canceled) {
		t.Fatalf("expected lost response: %v", e)
	}
	rows, e := f.q.SeeyonListWorkflowOperations(context.Background(), db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	if len(rows) != 1 || rows[0].State != OperationFailed || first.actualStarts != 1 {
		t.Fatalf("uncertain result not persisted: %+v", rows)
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET lease_until=now()-interval '1 second' WHERE workspace_id=$1 AND document_id=$2", ws, doc)
	second := &recoveringWorkflowExecutor{f: f}
	o.Executor = second
	s, e := o.Reconcile(context.Background(), ws, doc)
	s = mustStatus(t, s, e)
	if second.actualStarts != 0 || nodeState(t, s, "a").State != NodeRunning {
		t.Fatal("replayed committed timeout duplicated side effect")
	}
}
func TestWorkflowTakeoverFinishKeepsMissingParentPause(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Takeover(ctx, ws, doc, uid(f.user), s.Version, "b")
	s = mustStatus(t, s, e)
	if _, e = f.q.SeeyonSetWorkflowExecutionState(ctx, db.SeeyonSetWorkflowExecutionStateParams{WorkspaceID: ws, DocumentID: doc, State: ExecutionPaused, Reason: "workflow_parent_missing"}); e != nil {
		t.Fatal(e)
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.State != ExecutionPaused || s.Blocker != "workflow_parent_missing" || nodeState(t, s, "b").State != NodeReleased {
		t.Fatalf("takeover finish cleared parent-missing fence: %+v", s)
	}
	if _, e = o.Pause(ctx, ws, doc, uid(f.user), s.Version, false); e == nil {
		t.Fatal("takeover accidentally allowed missing-parent resume")
	}
}
func TestWorkflowAcceptUsesReleasedPredecessorCompletionEvidence(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Takeover(ctx, ws, doc, user, s.Version, "a")
	s = mustStatus(t, s, e)
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "b").State != NodeRunning {
		t.Fatal("released done predecessor did not release successor")
	}
	setWorkflowIssueState(t, f, g, "b", "in_review")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	predecessor, e := f.q.GetIssue(ctx, uid(g.Nodes[0].IssueID))
	if e != nil {
		t.Fatal(e)
	}
	if e = IssueDeleted(ctx, f.q, predecessor); e != nil {
		t.Fatal(e)
	}
	issue, e := f.q.GetIssue(ctx, uid(g.Nodes[1].IssueID))
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Accept(ctx, ws, doc, user, s.Version, "b", 1, issue.Revision)
	s = mustStatus(t, s, e)
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "b").State != NodeAccepted {
		t.Fatal("acceptance ignored released predecessor completion evidence")
	}
}
func TestWorkflowReplanRestoresAcceptanceActionForUnaffectedReview(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "b", "in_review")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	issue, e := f.q.GetIssue(ctx, uid(g.Nodes[1].IssueID))
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Accept(ctx, ws, doc, user, s.Version, "b", 1, issue.Revision)
	s = mustStatus(t, s, e)
	current := f.request(t, "GET", "/references/"+id, nil, 200)
	for i := range g.Nodes {
		if g.Nodes[i].ID == "c" {
			g.Nodes[i].Description += " revised independent branch"
		}
	}
	updated := f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(current), "graph": g}, 200)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(updated)}, 200)
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	s = mustStatus(t, s, e)
	node := nodeState(t, s, "b")
	if node.Round != 1 || node.State != NodeReview {
		t.Fatalf("replan changed independent review: %+v", node)
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "b").State != NodeAccepted {
		t.Fatal("independent pending acceptance was not preserved and completed after replan")
	}
	if count := f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id='b' AND kind='accept' AND state='completed'", id); count != 1 {
		t.Fatalf("independent acceptance was duplicated: %d", count)
	}
}
func TestWorkflowReworkReplaysUnrelatedStartAfterBackoff(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	base := o.Executor
	o.Executor = workflowExecutorFunc(func(c context.Context, op WorkflowOperation) (WorkflowOperationResult, error) {
		if op.Kind == OperationStart && op.NodeID == "c" {
			return WorkflowOperationResult{}, Fail(503, "workflow_runtime_offline")
		}
		return base.ExecuteWorkflowOperation(c, op)
	})
	s, e := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	rows, e := f.q.SeeyonListWorkflowOperations(ctx, db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	key := ""
	for _, op := range rows {
		if op.NodeID == "c" && op.Kind == OperationStart {
			if op.State != OperationFailed || op.Attempts != 1 {
				t.Fatalf("did not create backed-off parallel start: %+v", op)
			}
			key = op.OperationKey
		}
	}
	if key == "" {
		t.Fatal("failed parallel start missing")
	}
	setWorkflowIssueState(t, f, g, "b", "in_review")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Rework(ctx, ws, doc, user, s.Version, "b", "revise branch b only")
	s = mustStatus(t, s, e)
	receipt, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: key})
	if e != nil || receipt.State != OperationFailed {
		t.Fatalf("rework invalidated unrelated failed start: %+v %v", receipt, e)
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET lease_until=now()-interval '1 second' WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3", ws, doc, key)
	o.Executor = base
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	receipt, e = f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: key})
	if e != nil {
		t.Fatal(e)
	}
	if n := nodeState(t, s, "c"); n.State != NodeRunning || n.Round != 1 || receipt.State != OperationCompleted || receipt.Attempts != 2 {
		t.Fatalf("unrelated start did not replay after rework: %+v %+v", n, receipt)
	}
}
func TestWorkflowReworkExecutesUnrelatedPendingAcceptance(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	for _, node := range []string{"b", "c"} {
		setWorkflowIssueState(t, f, g, node, "in_review")
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	issue, e := f.q.GetIssue(ctx, uid(g.Nodes[2].IssueID))
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Accept(ctx, ws, doc, user, s.Version, "c", 1, issue.Revision)
	s = mustStatus(t, s, e)
	rows, e := f.q.SeeyonListWorkflowOperations(ctx, db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	key := ""
	for _, op := range rows {
		if op.NodeID == "c" && op.Kind == OperationAccept {
			key = op.OperationKey
			if op.State != OperationPending {
				t.Fatal("acceptance was not pending before unrelated rework")
			}
		}
	}
	if key == "" {
		t.Fatal("accept intent missing")
	}
	s, e = o.Rework(ctx, ws, doc, user, s.Version, "b", "correct branch b without discarding c acceptance")
	s = mustStatus(t, s, e)
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	receipt, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: key})
	if e != nil {
		t.Fatal(e)
	}
	issue, e = f.q.GetIssue(ctx, issue.ID)
	if e != nil {
		t.Fatal(e)
	}
	if n := nodeState(t, s, "c"); n.State != NodeAccepted || n.Round != 1 || issue.Status != "done" || receipt.State != OperationCompleted || receipt.Attempts != 1 {
		t.Fatalf("unrelated pending acceptance did not execute: %+v %+v", n, receipt)
	}
}
func TestWorkflowRetiredNodeSurvivesReplansAndCanBeReintroduced(t *testing.T) {
	f, o, id, original := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	apply := func(g Graph) ExecutionStatus {
		current := f.request(t, "GET", "/references/"+id, nil, 200)
		updated := f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(current), "graph": g}, 200)
		f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(updated)}, 200)
		s, e := o.Status(ctx, ws, doc)
		s = mustStatus(t, s, e)
		s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
		return mustStatus(t, s, e)
	}
	reduced := Graph{Nodes: []Node{original.Nodes[0], original.Nodes[1], original.Nodes[3]}, Edges: []Edge{original.Edges[0], original.Edges[2]}}
	s := apply(reduced)
	retired := nodeState(t, s, "c")
	if retired.State != NodeRetired {
		t.Fatal("removed node not retired")
	}
	reduced.Nodes[1].Description += " another update"
	s = apply(reduced)
	if n := nodeState(t, s, "c"); n.State != NodeRetired || n.Round != retired.Round {
		t.Fatalf("second replan changed retired history: %+v", n)
	}
	restored := Graph{Nodes: append(append([]Node{}, reduced.Nodes...), original.Nodes[2]), Edges: append([]Edge{}, original.Edges...)}
	s = apply(restored)
	if n := nodeState(t, s, "c"); n.State != NodeWaiting || n.Round != retired.Round+1 || n.IssueID != retired.IssueID {
		t.Fatalf("restored historical node did not get a new round with same binding: %+v", n)
	}
}
func TestWorkflowAbandonedManualRetryPreservesMonotonicFencing(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	op := WorkflowOperation{Generation: 1, Key: "global-abandoned", WorkspaceID: ws, DocumentID: doc, Kind: OperationCreateParent, PlanHash: s.PlanHash, OriginatorID: user}
	raw, _ := json.Marshal(op)
	_, e = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key, Kind: op.Kind, Payload: raw})
	if e != nil {
		t.Fatal(e)
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET state='abandoned',attempts=10,error='workflow_operation_failed',result='{\"receipt\":\"durable\"}' WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3", ws, doc, op.Key)
	stale, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.RetryAbandoned(ctx, ws, doc, user, s.Version)
	s = mustStatus(t, s, e)
	pending, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || pending.State != OperationPending || pending.Attempts != 10 || string(pending.Result) != string(stale.Result) {
		t.Fatalf("manual retry destroyed receipt/fencing: %+v %v", pending, e)
	}
	current, e := f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || current.Attempts != 11 {
		t.Fatalf("fencing counter recycled: %+v %v", current, e)
	}
	if e = o.finish(ctx, stale, op, WorkflowOperationResult{}, nil); e != nil {
		t.Fatal(e)
	}
	row, e := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || row.State != OperationWorking || row.Attempts != 11 {
		t.Fatal("stale callback won after manual retry")
	}
	if e = o.finish(ctx, current, op, WorkflowOperationResult{}, errors.New("still offline")); e != nil {
		t.Fatal(e)
	}
	row, e = f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || row.State != OperationAbandoned || row.Attempts != 11 {
		t.Fatal("manual retry granted an unbounded automatic retry budget")
	}
	s, e = o.RetryAbandoned(ctx, ws, doc, user, s.Version)
	s = mustStatus(t, s, e)
	current, e = f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || current.Attempts != 12 {
		t.Fatal("second explicit retry recycled counter")
	}
	if e = o.finish(ctx, current, op, WorkflowOperationResult{}, nil); e != nil {
		t.Fatal(e)
	}
	row, e = f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || row.State != OperationCompleted || row.Attempts != 12 {
		t.Fatal("global exhausted intent could not recover")
	}
}

func TestWorkflowDoesNotRefreshExhaustedStartsIndefinitely(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := t.Context()
	ws, doc := uid(f.ws), uid(id)
	claimed, err := o.prepare(ctx, ws, doc)
	if err != nil || claimed == nil || claimed.Kind != OperationStart {
		t.Fatalf("expected initial start, got %+v err=%v", claimed, err)
	}
	f.Exec(t, "UPDATE seeyon_workflow_node SET dispatched_issue_revision=1 WHERE document_id=$1 AND node_id=$2", doc, claimed.NodeID)
	exhaust := func(key, reason string) {
		t.Helper()
		f.Exec(t, "UPDATE seeyon_workflow_operation SET attempts=10, state='abandoned', error=$3, lease_until=NULL WHERE document_id=$1 AND operation_key=$2", doc, key, reason)
	}
	expectIdle := func() {
		t.Helper()
		if next, err := o.prepare(ctx, ws, doc); err != nil || next != nil {
			t.Fatalf("exhausted operation automatically retried: %+v err=%v", next, err)
		}
	}
	exhaust(claimed.OperationKey, "workflow_runtime_offline")
	expectIdle()

	const blockerFailure = "the issue is waiting for unfinished blockers"
	exhaust(claimed.OperationKey, blockerFailure)
	replacement, err := o.prepare(ctx, ws, doc)
	if err != nil || replacement == nil || replacement.Attempts != 1 || replacement.OperationKey == claimed.OperationKey {
		t.Fatalf("expected one independent replacement, got %+v err=%v", replacement, err)
	}
	exhaust(replacement.OperationKey, blockerFailure)
	expectIdle()
}

func TestWorkflowExhaustedRevisionNeedsMatchingLegacyWait(t *testing.T) {
	f, o, id, g := confirmedFixture(t)
	ctx := t.Context()
	ws, doc := uid(f.ws), uid(id)
	claimed, err := o.prepare(ctx, ws, doc)
	if err != nil || claimed == nil || claimed.Kind != OperationStart {
		t.Fatalf("expected an initial start, got %+v err=%v", claimed, err)
	}
	expectIdle := func(payload []byte) {
		t.Helper()
		f.Exec(t, "UPDATE seeyon_workflow_operation SET payload=$3,attempts=10,state='abandoned',error='revision_conflict',lease_until=NULL WHERE document_id=$1 AND operation_key=$2", doc, claimed.OperationKey, payload)
		if next, err := o.prepare(ctx, ws, doc); err != nil || next != nil {
			t.Fatalf("unrelated revision conflict was automatically retried: %+v err=%v", next, err)
		}
	}
	var op WorkflowOperation
	if err := json.Unmarshal(claimed.Payload, &op); err != nil {
		t.Fatal(err)
	}
	op.StartIssue = nil
	legacy, _ := json.Marshal(op)
	expectIdle(legacy) // No wait recorded.
	prerequisite := uid(f.Issue(t, "Manual prerequisite"))
	f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", op.IssueID)
	if err := f.q.AddIssueBlocker(ctx, db.AddIssueBlockerParams{WorkspaceID: ws, IssueID: op.IssueID, BlockerIssueID: prerequisite, CreatedByType: "member", CreatedByID: uid(f.user)}); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "DELETE FROM issue_blocker WHERE issue_id=$1", op.IssueID)
	expectIdle(claimed.Payload) // New starts already track member edits.
	op.IssueID = uid(g.Nodes[1].IssueID)
	unrelated, _ := json.Marshal(op)
	expectIdle(unrelated)
}

func TestWorkflowAbandonedTakeoverCanSafelyRetryOriginalIntent(t *testing.T) {
	f, o, id, _ := confirmedFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Takeover(ctx, ws, doc, user, s.Version, "b")
	s = mustStatus(t, s, e)
	rows, e := f.q.SeeyonListWorkflowOperations(ctx, db.SeeyonListWorkflowOperationsParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	var op WorkflowOperation
	for _, row := range rows {
		if row.Kind == OperationTakeover {
			if e = json.Unmarshal(row.Payload, &op); e != nil {
				t.Fatal(e)
			}
		}
	}
	if op.Key == "" {
		t.Fatal("takeover intent missing")
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET attempts=9 WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3", ws, doc, op.Key)
	claimed, e := f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil {
		t.Fatal(e)
	}
	if e = o.finish(ctx, claimed, op, WorkflowOperationResult{}, errors.New("lost response")); e != nil {
		t.Fatal(e)
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if n := nodeState(t, s, "b"); n.Reason == "workflow_takeover_pending" || len(n.AllowedActions) == 0 {
		t.Fatalf("exhausted takeover permanently froze node: %+v", n)
	}
	s, e = o.RetryAbandoned(ctx, ws, doc, user, s.Version)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "b").Reason != "workflow_takeover_pending" {
		t.Fatal("retried takeover did not restore mutation protection")
	}
	claimed, e = f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: op.Key})
	if e != nil || claimed.Attempts != 11 {
		t.Fatal("takeover retry did not preserve fencing counter")
	}
	if e = o.finish(ctx, claimed, op, WorkflowOperationResult{IssueID: op.IssueID}, nil); e != nil {
		t.Fatal(e)
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "b").State != NodeReleased {
		t.Fatal("exhausted takeover intent could not complete")
	}
}
func TestWorkflowPreviouslyAcceptedBlockedNodeRequiresClosureRework(t *testing.T) {
	for _, evidence := range []string{"issue_revision", "run_receipt"} {
		t.Run(evidence, func(t *testing.T) {
			f, o, id, _ := confirmedFixture(t)
			ctx := context.Background()
			ws, doc, user := uid(f.ws), uid(id), uid(f.user)
			nodes, e := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: doc})
			if e != nil {
				t.Fatal(e)
			}
			for _, n := range nodes {
				if n.NodeID == "a" {
					n.State = NodeAccepted
					n.AcceptedIssueRevision = 1
					if e = putNode(ctx, f.q, n); e != nil {
						t.Fatal(e)
					}
				}
				if n.NodeID == "b" {
					n.State = NodeBlocked
					n.Reason = "workflow_accepted_result_changed"
					if evidence == "issue_revision" {
						n.AcceptedIssueRevision = 7
					} else {
						n.AcceptedRunID = uid("00000000-0000-0000-0000-000000000001")
					}
					if e = putNode(ctx, f.q, n); e != nil {
						t.Fatal(e)
					}
				}
				if n.NodeID == "d" {
					n.State = NodeAccepted
					n.AcceptedIssueRevision = 5
					n.InputRounds = []byte(`{"b":1,"c":1}`)
					if e = putNode(ctx, f.q, n); e != nil {
						t.Fatal(e)
					}
				}
			}
			s, e := o.Status(ctx, ws, doc)
			s = mustStatus(t, s, e)
			if n := nodeState(t, s, "b"); len(n.AllowedActions) != 1 || n.AllowedActions[0] != OperationRework {
				t.Fatalf("offered stale-result bypass: %+v", n)
			}
			for _, command := range []string{OperationRetry, OperationTakeover} {
				var err error
				if command == OperationRetry {
					_, err = o.Retry(ctx, ws, doc, user, s.Version, "b")
				} else {
					_, err = o.Takeover(ctx, ws, doc, user, s.Version, "b")
				}
				var failure *Failure
				if !errors.As(err, &failure) || failure.ErrorCode != "workflow_rework_required" {
					t.Fatalf("%s bypassed accepted result closure: %v", command, err)
				}
			}
			unchanged, e := o.Status(ctx, ws, doc)
			unchanged = mustStatus(t, unchanged, e)
			if unchanged.Version != s.Version || nodeState(t, unchanged, "b").Round != 1 || nodeState(t, unchanged, "d").Round != 1 {
				t.Fatal("rejected bypass changed rounds/version")
			}
			s, e = o.Rework(ctx, ws, doc, user, s.Version, "b", "accepted result changed, rerun dependent closure")
			s = mustStatus(t, s, e)
			if nodeState(t, s, "b").Round != 2 || nodeState(t, s, "d").Round != 2 || nodeState(t, s, "d").State != NodeWaiting {
				t.Fatal("rework did not invalidate accepted descendant")
			}
			nodes, e = f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: doc})
			if e != nil {
				t.Fatal(e)
			}
			for _, n := range nodes {
				if n.NodeID == "b" {
					if hasAcceptedResult(n) {
						t.Fatal("new round retained acceptance evidence")
					}
					n.State = NodeBlocked
					n.Reason = "workflow_run_failed"
					if e = putNode(ctx, f.q, n); e != nil {
						t.Fatal(e)
					}
				}
			}
			s, e = o.Retry(ctx, ws, doc, user, s.Version, "b")
			s = mustStatus(t, s, e)
			if n := nodeState(t, s, "b"); n.State != NodeReady || n.Round != 2 {
				t.Fatalf("fresh transient failure cannot retry: %+v", n)
			}
			s, e = o.Takeover(ctx, ws, doc, user, s.Version, "b")
			s = mustStatus(t, s, e)
			if nodeState(t, s, "b").Reason != "workflow_takeover_pending" {
				t.Fatal("fresh round cannot be taken over after evidence cleared")
			}
		})
	}
}
