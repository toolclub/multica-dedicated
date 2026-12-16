package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5/pgtype"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type workflowTestExecutor struct {
	f     *apiFixture
	mu    sync.Mutex
	calls map[string]int
}

func (x *workflowTestExecutor) ExecuteWorkflowOperation(ctx context.Context, op WorkflowOperation) (WorkflowOperationResult, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.calls[op.Key]++
	if op.Kind == "takeover" {
		_, err := x.f.Pool.Exec(ctx, "UPDATE issue SET assignee_type='member',assignee_id=$2 WHERE id=$1", op.IssueID, op.OriginatorID)
		return WorkflowOperationResult{IssueID: op.IssueID}, err
	}

	if op.Kind == "review_notify" {
		return WorkflowOperationResult{IssueID: op.IssueID}, nil
	}
	if op.Kind != "start" && op.Kind != "accept" && op.Kind != "reopen_parent" {
		return WorkflowOperationResult{}, errors.New("unexpected test operation")
	}
	status := "todo"
	if op.Kind == "accept" {
		status = "done"
	}
	_, err := x.f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{ID: op.IssueID, WorkspaceID: op.WorkspaceID, Status: status})
	return WorkflowOperationResult{IssueID: op.IssueID}, err
}
func setupOrchestration(t *testing.T) (*apiFixture, *Orchestrator, string, Graph, *workflowTestExecutor) {
	t.Helper()
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parent := f.Issue(t, "Orchestration parent")
	g := Graph{Nodes: []Node{}, Edges: []Edge{{ID: "ab", Source: "a", Target: "b", Kind: "dependency"}, {ID: "ac", Source: "a", Target: "c", Kind: "dependency"}, {ID: "bd", Source: "b", Target: "d", Kind: "dependency"}, {ID: "cd", Source: "c", Target: "d", Kind: "dependency"}}}
	for _, id := range []string{"a", "b", "c", "d"} {
		issue := f.Issue(t, "Workflow node "+id, testutil.Cols{"parent_issue_id": parent, "assignee_type": "member", "assignee_id": f.user, "status": "backlog"})
		g.Nodes = append(g.Nodes, Node{ID: id, Title: "Node " + id, Description: "Deliver " + id, Assignee: &Assignee{Type: "member", ID: f.user}, IssueID: issue})
	}
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Engineered relay", "graph": g, "issue_id": parent}, 201)
	id := ref["id"].(string)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	x := &workflowTestExecutor{f: f, calls: map[string]int{}}
	o := &Orchestrator{Q: f.q, TX: f.Pool, Executor: x}
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_run", "seeyon_workflow_operation", "seeyon_workflow_node", "seeyon_workflow_execution"} {
			_, _ = f.Pool.Exec(context.Background(), "DELETE FROM "+table+" WHERE workspace_id=$1", uid(f.ws))
		}
	})
	return f, o, id, g, x
}
func mustStatus(t *testing.T, s ExecutionStatus, err error) ExecutionStatus {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func nodeState(t *testing.T, s ExecutionStatus, id string) ExecutionNode {
	t.Helper()
	for _, n := range s.Nodes {
		if n.NodeID == id {
			return n
		}
	}
	t.Fatalf("node %s missing", id)
	return ExecutionNode{}
}
func setWorkflowIssueState(t *testing.T, f *apiFixture, g Graph, id, status string) {
	t.Helper()
	for _, n := range g.Nodes {
		if n.ID == id {
			_, e := f.q.UpdateIssueStatus(context.Background(), db.UpdateIssueStatusParams{ID: uid(n.IssueID), WorkspaceID: uid(f.ws), Status: status})
			if e != nil {
				t.Fatal(e)
			}
			return
		}
	}
	t.Fatal("missing node")
}

func TestOrchestrationParallelJoinAndRepeatedReconcile(t *testing.T) {
	f, o, id, g, x := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.State != "unconfirmed" || len(s.IssueFacts) != 4 {
		t.Fatalf("legacy facts missing: %+v", s)
	}
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	s = mustStatus(t, s, e)
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State != "running" || nodeState(t, s, "b").State != "waiting" {
		t.Fatalf("initial dependency gate failed: %+v", s)
	}
	setWorkflowIssueState(t, f, g, "a", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "b").State != "running" || nodeState(t, s, "c").State != "running" {
		t.Fatal("parallel peers were not both released")
	}
	setWorkflowIssueState(t, f, g, "b", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "d").State != "waiting" {
		t.Fatal("join bypassed unfinished C")
	}
	setWorkflowIssueState(t, f, g, "c", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "d").State != "running" {
		t.Fatal("join did not release")
	}
	setWorkflowIssueState(t, f, g, "d", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.State != "completed" {
		t.Fatalf("not completed: %+v", s)
	}
	for range 3 {
		s, e = o.Reconcile(ctx, ws, doc)
		mustStatus(t, s, e)
	}
	for key, count := range x.calls {
		if count != 1 {
			t.Fatalf("operation %s repeated %d times", key, count)
		}
	}
}

func TestOrchestrationReworkInvalidatesOldDoneAndRetainsIssues(t *testing.T) {
	f, o, id, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	mustStatus(t, s, e)
	for _, id := range []string{"a", "b", "c", "d"} {
		s, e = o.Reconcile(ctx, ws, doc)
		mustStatus(t, s, e)
		setWorkflowIssueState(t, f, g, id, "done")
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	requestVersion := s.Version
	s, e = o.Rework(ctx, ws, doc, user, requestVersion, "a", "Requirements changed")
	s = mustStatus(t, s, e)
	receipt, err := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{
		WorkspaceID: ws, DocumentID: doc, OperationKey: reworkRequestKey(requestVersion, "a", "Requirements changed"),
	})
	if err != nil || receipt.Round != 2 {
		t.Fatalf("recorded rework round = %d, want 2: %v", receipt.Round, err)
	}
	for _, n := range s.Nodes {
		if n.Round != 2 || n.IssueID == "" {
			t.Fatalf("round or Issue lost: %+v", n)
		}
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State != "running" || nodeState(t, s, "b").State != "waiting" || nodeState(t, s, "c").State != "waiting" {
		t.Fatalf("old done results advanced new round: %+v", s)
	}
}

func TestOrchestrationReplanAndVersionConflict(t *testing.T) {
	f, o, id, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	s = mustStatus(t, s, e)
	oldVersion := s.Version
	s, e = o.Pause(ctx, ws, doc, user, s.Version, true)
	s = mustStatus(t, s, e)
	if _, e = o.Pause(ctx, ws, doc, user, oldVersion, false); e == nil {
		t.Fatal("stale pause version accepted")
	}
	oldHash := s.PlanHash
	g.Nodes[1].Description = "New B scope"
	ref := f.request(t, "GET", "/references/"+id, nil, 200)
	ref = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "graph": g}, 200)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	if _, e = o.Confirm(ctx, ws, doc, user, oldHash, false); e == nil {
		t.Fatal("old plan hash accepted")
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").Round != 1 || nodeState(t, s, "c").Round != 1 || nodeState(t, s, "b").Round != 2 || nodeState(t, s, "d").Round != 2 {
		t.Fatalf("replan affected wrong nodes: %+v", s)
	}
}

func TestOrchestrationAcceptUpdatesActualIssueAndRejectsStaleRevision(t *testing.T) {
	f, o, id, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	mustStatus(t, s, e)
	s, e = o.Reconcile(ctx, ws, doc)
	mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "in_review")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State != "review" {
		t.Fatal("delivery not awaiting review")
	}
	issue, e := f.q.GetIssue(ctx, uid(g.Nodes[0].IssueID))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Accept(ctx, ws, doc, user, s.Version, "a", 1, issue.Revision-1); e == nil {
		t.Fatal("stale acceptance succeeded")
	}
	s, e = o.Accept(ctx, ws, doc, user, s.Version, "a", 1, issue.Revision)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State != "review" {
		t.Fatal("accept command should commit intent before worker")
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	issue, e = f.q.GetIssue(ctx, uid(g.Nodes[0].IssueID))
	if e != nil {
		t.Fatal(e)
	}
	if issue.Status != "done" || nodeState(t, s, "a").State != "accepted" {
		t.Fatal("canvas acceptance and real Issue diverged")
	}
}

func TestOrchestrationConcurrentReconcilersDispatchOnce(t *testing.T) {
	f, o, id, _, x := setupOrchestration(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, uid(f.user), s.PlanHash, false)
	mustStatus(t, s, e)
	var wg sync.WaitGroup
	failures := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := o.Reconcile(ctx, ws, doc); failures <- err }()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(x.calls) != 1 {
		t.Fatalf("duplicate dispatch: %v", x.calls)
	}
	for _, count := range x.calls {
		if count != 1 {
			t.Fatalf("duplicate dispatch: %v", x.calls)
		}
	}
}

type recoveringWorkflowExecutor struct {
	f               *apiFixture
	failAfterCommit bool
	actualStarts    int
}

func (x *recoveringWorkflowExecutor) ExecuteWorkflowOperation(ctx context.Context, op WorkflowOperation) (WorkflowOperationResult, error) {
	issue, e := x.f.q.GetIssue(ctx, op.IssueID)
	if e != nil {
		return WorkflowOperationResult{}, e
	}
	result := WorkflowOperationResult{IssueID: op.IssueID}
	if issue.Status == "todo" {
		return result, nil
	}
	if _, e = x.f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{ID: op.IssueID, WorkspaceID: op.WorkspaceID, Status: "todo"}); e != nil {
		return result, e
	}
	x.actualStarts++
	if x.failAfterCommit {
		return result, errors.New("connection lost after durable Issue commit")
	}
	return result, nil
}
func TestOrchestrationRestartRecoversUnknownOperationOutcome(t *testing.T) {
	f, o, id, _, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	first := &recoveringWorkflowExecutor{f: f, failAfterCommit: true}
	o.Executor = first
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, uid(f.user), s.PlanHash, false)
	mustStatus(t, s, e)
	s, e = o.Reconcile(ctx, ws, doc)
	mustStatus(t, s, e)
	if first.actualStarts != 1 {
		t.Fatal("initial committed start missing")
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET state='working',lease_until=now()-interval '1 second' WHERE workspace_id=$1 AND document_id=$2", f.ws, id)
	second := &recoveringWorkflowExecutor{f: f}
	restarted := &Orchestrator{Q: f.q, TX: f.Pool, Executor: second}
	s, e = restarted.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if second.actualStarts != 0 || nodeState(t, s, "a").State != "running" {
		t.Fatal("restart duplicated an already committed operation")
	}
}

func TestOrchestrationReworkRequiresStoppedRuns(t *testing.T) {
	f, o, id, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, uid(f.user), s.PlanHash, false)
	s = mustStatus(t, s, e)
	runtime := f.Runtime(t, "Unsettled runtime")
	agent := f.Agent(t, "Unsettled agent", runtime)
	f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": g.Nodes[0].IssueID, "status": "running"})
	if _, e = o.Rework(ctx, ws, doc, uid(f.user), s.Version, "a", "Change scope"); e == nil {
		t.Fatal("running work was silently reassigned into a new round")
	}
	latest, e := o.Status(ctx, ws, doc)
	latest = mustStatus(t, latest, e)
	if nodeState(t, latest, "a").Round != 1 {
		t.Fatal("failed rework partially changed round")
	}
}

func TestOrchestrationDoesNotActivateCompletedLegacyWork(t *testing.T) {
	f, o, id, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	setWorkflowIssueState(t, f, g, "a", "done")
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if _, e = o.Confirm(ctx, ws, doc, uid(f.user), s.PlanHash, false); e == nil {
		t.Fatal("historical completed work activated")
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.State != "unconfirmed" {
		t.Fatal("failed activation left an execution")
	}
}

func TestOrchestrationContextAndCredentialConsentStayPinned(t *testing.T) {
	f, o, id, _, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	s = mustStatus(t, s, e)
	first, e := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	if first.RequestContext == "" || first.CredentialSharingConfirmed {
		t.Fatal("confirmation did not pin context or invented credential consent")
	}
	d, e := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
	if e != nil {
		t.Fatal(e)
	}
	f.Exec(t, "UPDATE issue SET description='A later message must not replace the goal' WHERE id=$1", str(d.IssueID))
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, true)
	mustStatus(t, s, e)
	latest, e := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil {
		t.Fatal(e)
	}
	if latest.RequestContext != first.RequestContext || !latest.CredentialSharingConfirmed {
		t.Fatal("same-plan consent changed goal or failed to persist")
	}
	other := f.User(t, "Other confirmer", "other-"+f.ws+"@test.invalid")
	f.Member(t, f.ws, other, "member")
	if _, e = o.Confirm(ctx, ws, doc, uid(other), s.PlanHash, false); e != nil {
		t.Fatal(e)
	}
	stillPinned, e := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: doc})
	if e != nil || stillPinned.ConfirmedBy != first.ConfirmedBy || stillPinned.CredentialSharingConfirmed != latest.CredentialSharingConfirmed {
		t.Fatal("another member changed the execution principal or borrowed credential consent")
	}
}

func TestOrchestrationMissingAgentRunCannotAcceptDoneIssue(t *testing.T) {
	f, o, id, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	runtime := f.Runtime(t, "Expected agent runtime")
	agent := f.Agent(t, "Expected worker", runtime)
	g.Nodes[0].Assignee = &Assignee{Type: "agent", ID: agent}
	f.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$1 WHERE id=$2", agent, g.Nodes[0].IssueID)
	ref := f.request(t, "GET", "/references/"+id, nil, 200)
	ref = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "graph": g}, 200)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, uid(f.user), s.PlanHash, false)
	mustStatus(t, s, e)
	f.Exec(t, "UPDATE seeyon_workflow_node SET state='running',dispatched_issue_revision=1 WHERE workspace_id=$1 AND document_id=$2 AND node_id='a'", f.ws, id)
	setWorkflowIssueState(t, f, g, "a", "done")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State == "accepted" || nodeState(t, s, "b").State != "waiting" {
		t.Fatalf("missing agent run was treated as success: %+v", s)
	}
}

func reviewNotificationCount(x *workflowTestExecutor) int {
	total := 0
	for key, count := range x.calls {
		if strings.HasPrefix(key, "review_notify:") {
			total += count
		}
	}
	return total
}
func TestOrchestrationReviewNotifiesOncePerRoundAcrossRestart(t *testing.T) {
	f, o, id, g, x := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	mustStatus(t, s, e)
	s, e = o.Reconcile(ctx, ws, doc)
	mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "in_review")
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if nodeState(t, s, "a").State != "review" || reviewNotificationCount(x) != 1 {
		t.Fatalf("review notification absent: %+v %v", s, x.calls)
	}
	restarted := &Orchestrator{Q: f.q, TX: f.Pool, Executor: x}
	for range 3 {
		s, e = restarted.Reconcile(ctx, ws, doc)
		s = mustStatus(t, s, e)
	}
	if reviewNotificationCount(x) != 1 {
		t.Fatal("restart duplicated review notification")
	}
	s, e = restarted.Rework(ctx, ws, doc, user, s.Version, "a", "Revise the deliverable")
	s = mustStatus(t, s, e)
	s, e = restarted.Reconcile(ctx, ws, doc)
	mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "in_review")
	s, e = restarted.Reconcile(ctx, ws, doc)
	mustStatus(t, s, e)
	if reviewNotificationCount(x) != 2 {
		t.Fatalf("new round did not get its own review notification: %v", x.calls)
	}
}

type failReviewNotificationExecutor struct{ delegate *workflowTestExecutor }

func (x *failReviewNotificationExecutor) ExecuteWorkflowOperation(ctx context.Context, op WorkflowOperation) (WorkflowOperationResult, error) {
	if op.Kind == "review_notify" {
		return WorkflowOperationResult{}, Fail(503, "temporary_review_notification_failure")
	}
	return x.delegate.ExecuteWorkflowOperation(ctx, op)
}
func TestOrchestrationFailedReviewNotificationRecoversAfterRestart(t *testing.T) {
	f, o, id, g, x := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	mustStatus(t, s, e)
	o.Executor = &failReviewNotificationExecutor{delegate: x}
	s, e = o.Reconcile(ctx, ws, doc)
	mustStatus(t, s, e)
	setWorkflowIssueState(t, f, g, "a", "in_review")
	s, e = o.Reconcile(ctx, ws, doc)
	mustStatus(t, s, e)
	if reviewNotificationCount(x) != 0 {
		t.Fatal("failed notification counted as delivered")
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET lease_until=now()-interval '1 second' WHERE workspace_id=$1 AND document_id=$2 AND kind='review_notify'", f.ws, id)
	restarted := &Orchestrator{Q: f.q, TX: f.Pool, Executor: x}
	s, e = restarted.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if reviewNotificationCount(x) != 1 || nodeState(t, s, "a").State != "review" {
		t.Fatal("durable review notification was lost or falsely accepted work")
	}
}

func TestOrchestrationCompletedParentReopensOnlyForExplicitRework(t *testing.T) {
	f, o, id, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	mustStatus(t, s, e)
	for _, nodeID := range []string{"a", "b", "c", "d"} {
		s, e = o.Reconcile(ctx, ws, doc)
		mustStatus(t, s, e)
		setWorkflowIssueState(t, f, g, nodeID, "done")
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	d, e := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: ws, ID: d.IssueID, Status: "done"})
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	parent, e := f.q.GetIssue(ctx, d.IssueID)
	if e != nil {
		t.Fatal(e)
	}
	if parent.Status != "done" {
		t.Fatal("completed parent reopened without a new request")
	}
	s, e = o.Rework(ctx, ws, doc, user, s.Version, "a", "Explicitly start a new revision")
	s = mustStatus(t, s, e)
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	parent, e = f.q.GetIssue(ctx, d.IssueID)
	if e != nil {
		t.Fatal(e)
	}
	if parent.Status != "todo" || nodeState(t, s, "a").Round != 2 || nodeState(t, s, "a").State != "running" {
		t.Fatalf("explicit rework did not reopen parent before dispatch: %+v", s)
	}
	_, e = f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: ws, ID: d.IssueID, Status: "cancelled"})
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.State != "paused" {
		t.Fatal("cancelled parent continued scheduling")
	}
	if _, e = o.Rework(ctx, ws, doc, user, s.Version, "a", "Must remain cancelled"); e == nil {
		t.Fatal("cancelled parent silently reopened")
	}
}

func TestOrchestrationNativeDetachPausesOnlyOrphanedCoordination(t *testing.T) {
	for _, scenario := range []string{"chat_with_parent", "chat_only", "parent_with_chat"} {
		t.Run(scenario, func(t *testing.T) {
			f, o, id, g, _ := setupOrchestration(t)
			ctx := context.Background()
			ws, doc := uid(f.ws), uid(id)
			runtime := f.Runtime(t, "Detach runtime")
			agent := f.Agent(t, "Detach coordinator", runtime)
			chat := f.ChatSession(t, agent)
			if scenario == "chat_only" {
				for i := range g.Nodes {
					g.Nodes[i].IssueID = ""
				}
				g.Description = "Deliver the explicitly confirmed request"
				ref := f.request(t, "POST", "/references", map[string]any{"name": "Chat-only reference", "graph": g, "chat_session_id": chat}, 201)
				id = ref["id"].(string)
				doc = uid(id)
				f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
			} else {
				f.Exec(t, "UPDATE seeyon_workflow_document SET chat_session_id=$1 WHERE id=$2", chat, id)
			}
			// The confirmed graph carries the goal even before the synthetic conversation
			// fixture has a generated assistant proposal.
			if scenario != "chat_only" {
				g.Description = "Deliver the explicitly confirmed request"
				ref := f.request(t, "GET", "/references/"+id, nil, 200)
				ref = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "graph": g}, 200)
				f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
			}
			s, e := o.Status(ctx, ws, doc)
			s = mustStatus(t, s, e)
			s, e = o.Confirm(ctx, ws, doc, uid(f.user), s.PlanHash, false)
			mustStatus(t, s, e)
			before, e := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
			if e != nil {
				t.Fatal(e)
			}
			if scenario == "parent_with_chat" {
				e = f.q.SeeyonDetachWorkflowIssue(ctx, before.IssueID)
			} else {
				e = f.q.SeeyonDetachWorkflowChat(ctx, uid(chat))
			}
			if e != nil {
				t.Fatal(e)
			}
			execution, e := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: doc})
			if e != nil {
				t.Fatal(e)
			}
			want := "paused"
			if scenario == "chat_with_parent" {
				want = "active"
			}
			if execution.State != want {
				t.Fatalf("state=%s want=%s", execution.State, want)
			}
			after, e := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
			if e != nil {
				t.Fatal(e)
			}
			if after.DeletedAt.Valid != (scenario == "chat_only") {
				t.Fatal("reference history/context unexpectedly deleted")
			}
			nodes, e := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: doc})
			if e != nil || len(nodes) != 4 {
				t.Fatalf("detach lost execution history: %v", e)
			}
		})
	}
}

func TestOrchestrationStatusShowsParentOperationFailureUntilRecovered(t *testing.T) {
	f, o, id, _, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc := uid(f.ws), uid(id)
	s, e := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, doc, uid(f.user), s.PlanHash, false)
	s = mustStatus(t, s, e)
	payload, _ := json.Marshal(WorkflowOperation{Generation: s.Generation, Key: "parent_failure", Kind: "create_parent", WorkspaceID: ws, DocumentID: doc, PlanHash: s.PlanHash})
	_, e = f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "parent_failure", Kind: "create_parent", Payload: payload})
	if e != nil {
		t.Fatal(e)
	}
	claimed, e := f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: "parent_failure"})
	if e != nil {
		t.Fatal(e)
	}
	e = f.q.SeeyonFinishWorkflowOperation(ctx, db.SeeyonFinishWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: claimed.OperationKey, Attempts: claimed.Attempts, State: "failed", Result: []byte("{}"), Error: "workflow_coordinator_unavailable"})
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.Blocker != "workflow_coordinator_unavailable" {
		t.Fatalf("parent-level failure hidden: %+v", s)
	}
	e = f.q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ws, DocumentID: doc, OperationKey: claimed.OperationKey, Result: []byte("{}")})
	if e != nil {
		t.Fatal(e)
	}
	s, e = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, e)
	if s.Blocker != "" {
		t.Fatal("recovered parent failure remained visible")
	}
}

func TestOrchestrationRequestContextIsolatedWhenChatReusesDifferentWorkflows(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	ws := uid(f.ws)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtime := f.Runtime(t, "Context runtime")
	agent := f.Agent(t, "Context Mika", runtime)
	chat := f.ChatSession(t, agent)
	t.Cleanup(func() {
		_, _ = f.Pool.Exec(context.Background(), "DELETE FROM chat_message WHERE chat_session_id=$1", chat)
	})
	newReference := func(name string) (string, int32) {
		g := f.graph()
		g.Description = name + " confirmed goal"
		ref := f.request(t, "POST", "/references", map[string]any{"name": name, "graph": g, "chat_session_id": chat}, 201)
		id := ref["id"].(string)
		ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
		return id, int32(ref["active_revision"].(float64))
	}
	taskFor := func(id string, revision int32) pgtype.UUID {
		task := uid(f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "chat_session_id": chat, "status": "completed", "originator_user_id": f.user, "accountable_user_id": f.user}))
		_, e := f.q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{TaskID: task, DocumentID: uid(id), Revision: revision, Text: "Pinned reference", WorkspaceID: ws})
		if e != nil {
			t.Fatal(e)
		}
		return task
	}
	message := func(role, content string, task pgtype.UUID) {
		_, e := f.q.CreateChatMessage(ctx, db.CreateChatMessageParams{ChatSessionID: uid(chat), Role: role, Content: content, TaskID: task})
		if e != nil {
			t.Fatal(e)
		}
	}
	oldID, oldRevision := newReference("Old flow")
	oldTask := taskFor(oldID, oldRevision)
	message("user", "OldFlowSecretDoNotCopy", oldTask)
	message("assistant", "OldFlowProposalDoNotCopy", oldTask)
	if e := f.q.SeeyonDetachWorkflowChat(ctx, uid(chat)); e != nil {
		t.Fatal(e)
	}
	message("user", "UnattachedPrivateMessageDoNotCopy", pgtype.UUID{})
	newID, newRevision := newReference("New flow")
	newTask := taskFor(newID, newRevision)
	message("user", "NewFlowGoalMustBePresent", newTask)
	message("assistant", "NewFlowProposalMustBePresent", newTask)
	o := &Orchestrator{Q: f.q, TX: f.Pool}
	s, e := o.Status(ctx, ws, uid(newID))
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, uid(newID), uid(f.user), s.PlanHash, false)
	mustStatus(t, s, e)
	t.Cleanup(func() { _ = DeleteExecutionWorkspace(context.Background(), f.q, ws) })
	execution, e := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: uid(newID)})
	if e != nil {
		t.Fatal(e)
	}
	for _, required := range []string{"New flow confirmed goal", "NewFlowGoalMustBePresent", "NewFlowProposalMustBePresent"} {
		if !strings.Contains(execution.RequestContext, required) {
			t.Fatalf("new workflow context missing %q", required)
		}
	}
	for _, excluded := range []string{"OldFlowSecretDoNotCopy", "OldFlowProposalDoNotCopy", "UnattachedPrivateMessageDoNotCopy"} {
		if strings.Contains(execution.RequestContext, excluded) {
			t.Fatalf("unrelated conversation leaked into workflow context: %q", excluded)
		}
	}
}

func TestOrchestrationQuickCreateRequestUsesOnlyAttachedOwnerAndWorkspace(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	ws := uid(f.ws)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtime := f.Runtime(t, "Quick-create context runtime")
	agent := f.Agent(t, "Quick-create Mika", runtime)
	newReference := func(name, description string) (string, int32) {
		g := f.graph()
		g.Description = description
		ref := f.request(t, "POST", "/references", map[string]any{"name": name, "graph": g}, 201)
		id := ref["id"].(string)
		ref = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
		return id, int32(ref["active_revision"].(float64))
	}
	attach := func(document string, revision int32, prompt, originator, requester, taskWorkspace string) {
		contextJSON, _ := json.Marshal(map[string]string{"type": "quick_create", "prompt": prompt, "requester_id": requester, "workspace_id": taskWorkspace})
		task := uid(f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "workspace_id": taskWorkspace, "status": "completed", "originator_user_id": originator, "accountable_user_id": originator, "context": json.RawMessage(contextJSON)}))
		_, e := f.q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{TaskID: task, DocumentID: uid(document), Revision: revision, Text: "Applied workflow reference", WorkspaceID: ws})
		if e != nil {
			t.Fatal(e)
		}
	}
	id, revision := newReference("Target quick-create", "Generic template constraints")
	attach(id, revision, "ActualQuickCreateGoalMustSurvive", f.user, f.user, f.ws)
	otherUser := f.User(t, "Other quick-create owner", "other-quick-"+f.ws+"@test.invalid")
	f.Member(t, f.ws, otherUser, "member")
	attach(id, revision, "OtherUserGoalMustNotLeak", otherUser, otherUser, f.ws)
	attach(id, revision, "ForgedRequesterGoalMustNotLeak", f.user, otherUser, f.ws)
	otherWorkspace := f.Workspace(t, "Other quick-create workspace", "other-quick-"+f.ws)
	attach(id, revision, "OtherWorkspaceGoalMustNotLeak", f.user, f.user, otherWorkspace)
	otherID, otherRevision := newReference("Other reference", "")
	attach(otherID, otherRevision, "OtherDocumentGoalMustNotLeak", f.user, f.user, f.ws)
	o := &Orchestrator{Q: f.q, TX: f.Pool}
	s, e := o.Status(ctx, ws, uid(id))
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, uid(id), uid(f.user), s.PlanHash, false)
	mustStatus(t, s, e)
	t.Cleanup(func() { _ = DeleteExecutionWorkspace(context.Background(), f.q, ws) })
	execution, e := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: uid(id)})
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(execution.RequestContext, "ActualQuickCreateGoalMustSurvive") {
		t.Fatal("quick-create request lost behind generic template text")
	}
	for _, excluded := range []string{"OtherUserGoalMustNotLeak", "ForgedRequesterGoalMustNotLeak", "OtherWorkspaceGoalMustNotLeak", "OtherDocumentGoalMustNotLeak"} {
		if strings.Contains(execution.RequestContext, excluded) {
			t.Fatalf("foreign source entered request context: %s", excluded)
		}
	}
	s, e = o.Status(ctx, ws, uid(otherID))
	s = mustStatus(t, s, e)
	s, e = o.Confirm(ctx, ws, uid(otherID), uid(f.user), s.PlanHash, false)
	mustStatus(t, s, e)
	promptOnly, e := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: uid(otherID)})
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(promptOnly.RequestContext, "OtherDocumentGoalMustNotLeak") || strings.Contains(promptOnly.RequestContext, "ActualQuickCreateGoalMustSurvive") {
		t.Fatal("prompt-only reference failed or borrowed another document goal")
	}
	emptyID, emptyRevision := newReference("No legal source", "")
	attach(emptyID, emptyRevision, "ForeignOnlyGoal", otherUser, otherUser, f.ws)
	s, e = o.Status(ctx, ws, uid(emptyID))
	s = mustStatus(t, s, e)
	if _, e = o.Confirm(ctx, ws, uid(emptyID), uid(f.user), s.PlanHash, false); e == nil {
		t.Fatal("foreign-only quick-create request authorized confirmation")
	}
}
