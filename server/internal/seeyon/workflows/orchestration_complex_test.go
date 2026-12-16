package workflows

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type complexWorkflowFixture struct {
	f        *apiFixture
	o        *Orchestrator
	id       string
	g        Graph
	executor *workflowTestExecutor
}

func complexWorkflow(t *testing.T) complexWorkflowFixture {
	t.Helper()
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parent := f.Issue(t, "Fifteen-node delivery")
	g := Graph{Nodes: []Node{}, Edges: []Edge{}}
	for i := 0; i < 15; i++ {
		id := fmt.Sprintf("n%02d", i)
		issue := f.Issue(t, "Delivery "+id, testutil.Cols{"parent_issue_id": parent, "assignee_type": "member", "assignee_id": f.user, "status": "backlog"})
		g.Nodes = append(g.Nodes, Node{ID: id, Title: "Deliver " + id, Description: "Complete and verify " + id, Assignee: &Assignee{Type: "member", ID: f.user}, IssueID: issue, RequiresConfirmation: i == 10})
	}
	for i, pair := range [][2]int{{0, 1}, {0, 2}, {0, 3}, {1, 4}, {1, 5}, {2, 6}, {2, 7}, {3, 8}, {3, 9}, {4, 10}, {5, 10}, {6, 11}, {7, 11}, {8, 12}, {9, 12}, {10, 13}, {11, 13}, {12, 13}, {13, 14}} {
		g.Edges = append(g.Edges, Edge{ID: fmt.Sprintf("edge-%d", i), Source: fmt.Sprintf("n%02d", pair[0]), Target: fmt.Sprintf("n%02d", pair[1]), Kind: "dependency"})
	}
	d := f.request(t, "POST", "/references", map[string]any{"name": "Fifteen-node delivery", "graph": g, "issue_id": parent}, 201)
	id := d["id"].(string)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(d)}, 200)
	x := &workflowTestExecutor{f: f, calls: map[string]int{}}
	o := &Orchestrator{Q: f.q, TX: f.Pool, Executor: x}
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_run", "seeyon_workflow_operation", "seeyon_workflow_node", "seeyon_workflow_execution"} {
			_, _ = f.Pool.Exec(context.Background(), "DELETE FROM "+table+" WHERE workspace_id=$1", uid(f.ws))
		}
	})
	s, err := o.Status(context.Background(), uid(f.ws), uid(id))
	s = mustStatus(t, s, err)
	s, err = o.Confirm(context.Background(), uid(f.ws), uid(id), uid(f.user), s.PlanHash, false)
	mustStatus(t, s, err)
	return complexWorkflowFixture{f: f, o: o, id: id, g: g, executor: x}
}

func (c complexWorkflowFixture) reconcile(t *testing.T) ExecutionStatus {
	t.Helper()
	s, err := c.o.Reconcile(context.Background(), uid(c.f.ws), uid(c.id))
	return mustStatus(t, s, err)
}

func (c complexWorkflowFixture) status(t *testing.T) ExecutionStatus {
	t.Helper()
	s, err := c.o.Status(context.Background(), uid(c.f.ws), uid(c.id))
	return mustStatus(t, s, err)
}

func (c complexWorkflowFixture) finish(t *testing.T, ids ...int) ExecutionStatus {
	t.Helper()
	for _, i := range ids {
		setWorkflowIssueState(t, c.f, c.g, fmt.Sprintf("n%02d", i), "done")
	}
	return c.reconcile(t)
}

func (c complexWorkflowFixture) apply(t *testing.T, g Graph) ExecutionStatus {
	t.Helper()
	d := c.f.request(t, "GET", "/references/"+c.id, nil, 200)
	d = c.f.request(t, "PATCH", "/references/"+c.id, map[string]any{"version": version(d), "graph": g}, 200)
	c.f.request(t, "POST", "/references/"+c.id+"/apply", map[string]any{"version": version(d)}, 200)
	return c.status(t)
}

func assertComplexStates(t *testing.T, s ExecutionStatus, state string, ids ...int) {
	t.Helper()
	for _, i := range ids {
		n := nodeState(t, s, fmt.Sprintf("n%02d", i))
		if n.State != state {
			t.Fatalf("%s = %s, want %s (round %d)", n.NodeID, n.State, state, n.Round)
		}
	}
}

func TestComplexWorkflowParallelJoinsRetryAndSecondDelivery(t *testing.T) {
	c := complexWorkflow(t)
	ctx := context.Background()
	ws, doc, user := uid(c.f.ws), uid(c.id), uid(c.f.user)
	s := c.reconcile(t)
	assertComplexStates(t, s, NodeRunning, 0)
	assertComplexStates(t, s, NodeWaiting, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14)
	s = c.finish(t, 0)
	assertComplexStates(t, s, NodeRunning, 1, 2, 3)
	s = c.finish(t, 1, 2, 3)
	assertComplexStates(t, s, NodeRunning, 4, 5, 6, 7, 8, 9)
	setWorkflowIssueState(t, c.f, c.g, "n07", "cancelled")
	s = c.reconcile(t)
	failed := nodeState(t, s, "n07")
	assertComplexStates(t, s, NodeBlocked, 7)
	s, err := c.o.Retry(ctx, ws, doc, user, s.Version, "n07")
	mustStatus(t, s, err)
	s = c.reconcile(t)
	if n := nodeState(t, s, "n07"); n.State != NodeRunning || n.Round != failed.Round || n.DispatchEpoch <= failed.DispatchEpoch {
		t.Fatalf("retry lost same-round fencing: %+v", n)
	}
	s = c.finish(t, 4, 6, 8)
	assertComplexStates(t, s, NodeWaiting, 10, 11, 12, 13, 14)
	s = c.finish(t, 5, 7, 9)
	assertComplexStates(t, s, NodeRunning, 10, 11, 12)
	s = c.finish(t, 10, 11, 12)
	assertComplexStates(t, s, NodeReview, 10)
	assertComplexStates(t, s, NodeWaiting, 13, 14)
	issue, err := c.f.q.GetIssue(ctx, uid(c.g.Nodes[10].IssueID))
	if err != nil {
		t.Fatal(err)
	}
	s, err = c.o.Accept(ctx, ws, doc, user, s.Version, "n10", 1, issue.Revision)
	mustStatus(t, s, err)
	s = c.reconcile(t)
	assertComplexStates(t, s, NodeRunning, 13)
	s = c.finish(t, 13)
	assertComplexStates(t, s, NodeRunning, 14)
	s = c.finish(t, 14)
	if s.State != ExecutionCompleted {
		t.Fatalf("15-node delivery did not complete: %+v", s)
	}
	before := executionSnapshot(t, c.f, c.id)
	for i := 0; i < 3; i++ {
		c.reconcile(t)
	}
	if !reflect.DeepEqual(before, executionSnapshot(t, c.f, c.id)) {
		t.Fatal("completed sweeps mutated delivery history")
	}
	prior := s
	s, err = c.o.Rework(ctx, ws, doc, user, s.Version, "n02", "New implementation constraints")
	s = mustStatus(t, s, err)
	for _, i := range []int{0, 1, 3, 4, 5, 8, 9, 10, 12} {
		id := fmt.Sprintf("n%02d", i)
		if !reflect.DeepEqual(nodeState(t, prior, id), nodeState(t, s, id)) {
			t.Fatalf("rework mutated independent result %s", id)
		}
	}
	s = c.reconcile(t)
	assertComplexStates(t, s, NodeRunning, 2)
	assertComplexStates(t, s, NodeWaiting, 6, 7, 11, 13, 14)
	for _, i := range []int{2, 6, 7, 11, 13, 14} {
		n := nodeState(t, s, fmt.Sprintf("n%02d", i))
		if n.Round != 2 || n.IssueID != c.g.Nodes[i].IssueID {
			t.Fatalf("rework lost binding/new round: %+v", n)
		}
	}
	c.finish(t, 2)
	c.finish(t, 6, 7)
	c.finish(t, 11)
	c.finish(t, 13)
	s = c.finish(t, 14)
	if s.State != ExecutionCompleted {
		t.Fatal("second delivery did not finish")
	}
	for key, calls := range c.executor.calls {
		if calls != 1 {
			t.Fatalf("operation %s dispatched %d times", key, calls)
		}
	}
	if count := c.f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id='n07' AND kind='start' AND state='completed'", doc); count != 3 {
		t.Fatalf("initial/retry/rework receipts lost: %d", count)
	}
}

func TestComplexWorkflowPausedRepeatedGraphEditsPreserveUnrelatedHistory(t *testing.T) {
	c := complexWorkflow(t)
	ctx := context.Background()
	ws, doc, user := uid(c.f.ws), uid(c.id), uid(c.f.user)
	c.reconcile(t)
	s := c.finish(t, 0)
	s, err := c.o.Pause(ctx, ws, doc, user, s.Version, true)
	s = mustStatus(t, s, err)
	independent := nodeState(t, s, "n03")
	parent, err := c.f.q.GetIssue(ctx, uid(c.g.Nodes[0].IssueID))
	if err != nil {
		t.Fatal(err)
	}
	extra := Node{ID: "extra", Title: "Additional review", Description: "Check newly discovered constraints", Assignee: &Assignee{Type: "member", ID: c.f.user}, IssueID: c.f.Issue(t, "Additional review", testutil.Cols{"parent_issue_id": str(parent.ParentIssueID), "assignee_type": "member", "assignee_id": c.f.user, "status": "backlog"})}
	g := Graph{Nodes: append([]Node{}, c.g.Nodes...), Edges: append([]Edge{}, c.g.Edges...)}
	for cycle := 0; cycle < 3; cycle++ {
		g.Nodes = append(g.Nodes, extra)
		g.Edges = append(g.Edges, Edge{ID: "extra-in", Source: "n01", Target: "extra", Kind: "dependency"}, Edge{ID: "extra-out", Source: "extra", Target: "n10", Kind: "dependency"})
		s = c.apply(t, g)
		s, err = c.o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
		s = mustStatus(t, s, err)
		added := nodeState(t, s, "extra")
		if s.State != ExecutionPaused || added.State != NodeWaiting || added.Round != int32(cycle+1) || added.IssueID != extra.IssueID {
			t.Fatalf("paused add/reintroduction corrupted node: %+v / %s", added, s.State)
		}
		before := executionSnapshot(t, c.f, c.id)
		c.reconcile(t)
		if !reflect.DeepEqual(before, executionSnapshot(t, c.f, c.id)) {
			t.Fatal("paused plan dispatched or changed history")
		}
		g.Nodes = g.Nodes[:len(g.Nodes)-1]
		g.Edges = g.Edges[:len(g.Edges)-2]
		s = c.apply(t, g)
		s, err = c.o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
		s = mustStatus(t, s, err)
		retired := nodeState(t, s, "extra")
		if retired.State != NodeRetired || retired.Round != added.Round || retired.DispatchEpoch <= added.DispatchEpoch {
			t.Fatalf("retirement lost history/fence: %+v", retired)
		}
		if !reflect.DeepEqual(independent, nodeState(t, s, "n03")) {
			t.Fatal("independent running branch changed during paused edits")
		}
	}
	if s.State != ExecutionPaused {
		t.Fatal("confirmation silently resumed flow")
	}
	s, err = c.o.Pause(ctx, ws, doc, user, s.Version, false)
	mustStatus(t, s, err)
	s = c.reconcile(t)
	if nodeState(t, s, "extra").State != NodeRetired {
		t.Fatal("resume revived removed node")
	}
}

func TestComplexWorkflowConcurrentCommandsHaveOneLinearHistory(t *testing.T) {
	c := complexWorkflow(t)
	ctx := context.Background()
	ws, doc, user := uid(c.f.ws), uid(c.id), uid(c.f.user)
	s := c.status(t)
	start := make(chan struct{})
	type result struct {
		node string
		err  error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, id := range []string{"n01", "n02"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			<-start
			_, err := c.o.Rework(ctx, ws, doc, user, s.Version, id, "Concurrent branch change")
			results <- result{id, err}
		}(id)
	}
	close(start)
	wg.Wait()
	close(results)
	for r := range results {
		if r.err != nil {
			t.Fatalf("independent node %s was blocked: %v", r.node, r.err)
		}
	}
	s = c.status(t)
	if s.Version != 3 || s.Generation != 3 || nodeState(t, s, "n01").Round != 2 || nodeState(t, s, "n02").Round != 2 || nodeState(t, s, "n13").Round != 1 {
		t.Fatalf("concurrent branches restarted their untouched join or lost a root correction: %+v", s)
	}
	g := Graph{Nodes: append([]Node{}, c.g.Nodes...), Edges: append([]Edge{}, c.g.Edges...)}
	g.Nodes[3].Description = "Updated independent specification"
	s = c.apply(t, g)
	beforeGeneration := s.Generation
	start = make(chan struct{})
	confirmErrors := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := c.o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
			confirmErrors <- err
		}()
	}
	close(start)
	wg.Wait()
	close(confirmErrors)
	for err := range confirmErrors {
		if err != nil {
			t.Fatal(err)
		}
	}
	s = c.status(t)
	if s.Generation != beforeGeneration+1 || nodeState(t, s, "n03").Round != 2 || nodeState(t, s, "n13").Round != 2 {
		t.Fatalf("same-plan confirmation duplicated replan: %+v", s)
	}
	if nodeState(t, s, "n01").Round != 2 || nodeState(t, s, "n02").Round != 2 {
		t.Fatal("confirmation reset unrelated branches")
	}
}

func TestComplexWorkflowManualBranchOffSwitchAndParentProtection(t *testing.T) {
	c := complexWorkflow(t)
	ctx := context.Background()
	ws, doc, user := uid(c.f.ws), uid(c.id), uid(c.f.user)
	s := c.status(t)
	s, err := c.o.Takeover(ctx, ws, doc, user, s.Version, "n01")
	mustStatus(t, s, err)
	s = c.reconcile(t)
	released := nodeState(t, s, "n01")
	if released.State != NodeReleased {
		t.Fatal("takeover did not finish")
	}
	c.f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
	d, err := c.f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := c.f.q.GetIssue(ctx, d.IssueID)
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardIssueDelete(ctx, c.f.q, parent), "workflow_parent_execution_incomplete")
	s, err = c.o.Rework(ctx, ws, doc, user, s.Version, "n00", "Changed shared requirements")
	s = mustStatus(t, s, err)
	if n := nodeState(t, s, "n01"); n.State != NodeReleased || n.IssueID != released.IssueID || n.Round != released.Round {
		t.Fatalf("lost manual control: %+v", n)
	}
	released = nodeState(t, s, "n01")
	s = c.reconcile(t)
	s, err = c.o.Rework(ctx, ws, doc, user, s.Version, "n02", "Independent implementation change")
	s = mustStatus(t, s, err)
	if !reflect.DeepEqual(released, nodeState(t, s, "n01")) {
		t.Fatal("independent rework revoked manual control")
	}
	s = c.finish(t, 0)
	assertComplexStates(t, s, NodeRunning, 2, 3)
	assertComplexStates(t, s, NodeWaiting, 4, 5)
	s = c.finish(t, 1)
	assertComplexStates(t, s, NodeRunning, 4, 5)
	if nodeState(t, s, "n01").State != NodeReleased {
		t.Fatal("manual completion changed ownership")
	}
}
