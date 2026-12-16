package workflows

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func releasedNodeFixture(t *testing.T) (*apiFixture, *Orchestrator, string, Graph) {
	t.Helper()
	f, o, id, g := confirmedFixture(t)
	ctx := context.Background()
	s, err := o.Status(ctx, uid(f.ws), uid(id))
	s = mustStatus(t, s, err)
	s, err = o.Takeover(ctx, uid(f.ws), uid(id), uid(f.user), s.Version, "b")
	mustStatus(t, s, err)
	s, err = o.Reconcile(ctx, uid(f.ws), uid(id))
	s = mustStatus(t, s, err)
	if nodeState(t, s, "b").State != NodeReleased {
		t.Fatal("fixture did not complete native takeover")
	}
	return f, o, id, g
}

func executionSnapshot(t *testing.T, f *apiFixture, id string) []byte {
	t.Helper()
	ctx := context.Background()
	ex, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: uid(id)})
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: uid(f.ws), DocumentID: uid(id)})
	if err != nil {
		t.Fatal(err)
	}
	ops, err := f.q.SeeyonListWorkflowOperations(ctx, db.SeeyonListWorkflowOperationsParams{WorkspaceID: uid(f.ws), DocumentID: uid(id)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]any{ex, nodes, ops})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestReleasedDescendantSurvivesRework(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(map[bool]string{true: "queued", false: "direct"}[queued], func(t *testing.T) {
			f, o, id, g := releasedNodeFixture(t)
			ctx := t.Context()
			ws, doc, user := uid(f.ws), uid(id), uid(f.user)
			s, err := o.Status(ctx, ws, doc)
			s = mustStatus(t, s, err)
			manual := nodeState(t, s, "b")
			issue, err := f.q.GetIssue(ctx, uid(manual.IssueID))
			if err != nil {
				t.Fatal(err)
			}
			request := o.Rework
			if queued {
				request = o.QueueWorkflowRework
			}
			_, err = request(ctx, ws, doc, user, s.Version, "a", "Recheck the earlier requirements")
			if err != nil {
				t.Fatal(err)
			}
			s, err = o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			after, err := f.q.GetIssue(ctx, issue.ID)
			if err != nil || !reflect.DeepEqual(issue, after) {
				t.Fatal("manual issue changed during rework", err)
			}
			if n := nodeState(t, s, "b"); n.State != NodeReleased || n.Round != manual.Round || n.IssueID != manual.IssueID || n.RunID != manual.RunID {
				t.Fatalf("manual task was reassigned: %+v", n)
			}
			if nodeState(t, s, "a").Round != 2 {
				t.Fatal("upstream did not restart")
			}
			setWorkflowIssueState(t, f, g, "a", "done")
			s, err = o.Reconcile(ctx, ws, doc)
			mustStatus(t, s, err)
			setWorkflowIssueState(t, f, g, "c", "done")
			s, err = o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			if nodeState(t, s, "d").State != NodeWaiting {
				t.Fatal("skipped unfinished human work")
			}
			setWorkflowIssueState(t, f, g, "b", "done")
			s, err = o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			if nodeState(t, s, "d").State != NodeRunning {
				t.Fatal("manual completion did not release join")
			}
		})
	}
}

func TestReleasedNodePreservesManualOwnershipAcrossReplans(t *testing.T) {
	for _, change := range []string{"description", "node-description", "assignee", "predecessor", "remove"} {
		t.Run(change, func(t *testing.T) {
			f, o, id, g := releasedNodeFixture(t)
			ctx := context.Background()
			original := g
			switch change {
			case "description":
				g.Description = "Deliver the next version"
			case "node-description":
				g.Nodes[1].Description = "A different manually controlled delivery"
			case "assignee":
				person := f.User(t, "New owner", "released-owner@example.test")
				f.Member(t, f.ws, person, "member")
				g.Nodes[1].Assignee = &Assignee{Type: "member", ID: person}
			case "predecessor":
				g.Edges = append(g.Edges[1:], Edge{ID: "cb", Source: "c", Target: "b", Kind: "dependency"})
			case "remove":
				g.Nodes = []Node{g.Nodes[0], g.Nodes[2], g.Nodes[3]}
				g.Edges = []Edge{g.Edges[1], g.Edges[3]}
			}
			current := f.request(t, "GET", "/references/"+id, nil, 200)
			updated := f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(current), "graph": g}, 200)
			if change == "description" {
				nodes, err := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: uid(f.ws), DocumentID: uid(id)})
				if err != nil {
					t.Fatal(err)
				}
				f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(updated)}, 200)
				if err := o.advancePlanUpdate(ctx, uid(f.ws), uid(id)); err != nil {
					t.Fatal(err)
				}
				after, err := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: uid(f.ws), DocumentID: uid(id)})
				if err != nil || !reflect.DeepEqual(nodes, after) {
					t.Fatal("delivery notes reset manually controlled or independent nodes")
				}
				return
			}
			f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(updated)}, 200)
			if err := o.advancePlanUpdate(ctx, uid(f.ws), uid(id)); err != nil {
				t.Fatal(err)
			}
			s, err := o.Status(ctx, uid(f.ws), uid(id))
			n := nodeState(t, mustStatus(t, s, err), "b")
			want := NodeReleased
			if change == "remove" {
				want = NodeRetired
			}
			if n.State != want || n.RunID != "" {
				t.Fatalf("manual ownership lost: %+v", n)
			}
			issue, err := f.q.GetIssue(ctx, uid(n.IssueID))
			if err != nil || issue.AssigneeID != uid(f.user) {
				t.Fatal("lost original task owner", err)
			}
			if change == "remove" {
				current := f.request(t, "GET", "/references/"+id, nil, 200)
				updated := f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(current), "graph": original}, 200)
				f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(updated)}, 200)
				s, err := o.Reconcile(ctx, uid(f.ws), uid(id))
				restored := nodeState(t, mustStatus(t, s, err), "b")
				if restored.State != NodeReleased || restored.IssueID != n.IssueID || restored.RunID != "" {
					t.Fatalf("reintroduced node lost manual ownership: %+v", restored)
				}
			}
		})
	}
}

func TestReleasedNodeDoesNotBlockIndependentBranchOrLayout(t *testing.T) {
	f, o, id, g := releasedNodeFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	s, err := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, err)
	released := nodeState(t, s, "b")
	before := executionSnapshot(t, f, id)
	s, err = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	mustStatus(t, s, err)
	if !reflect.DeepEqual(before, executionSnapshot(t, f, id)) {
		t.Fatal("same-plan confirmation changed execution")
	}
	g.Nodes[1].Position.X += 250
	current := f.request(t, "GET", "/references/"+id, nil, 200)
	updated := f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(current), "graph": g}, 200)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(updated)}, 200)
	s, err = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, err)
	s, err = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	s = mustStatus(t, s, err)
	if !reflect.DeepEqual(before, executionSnapshot(t, f, id)) {
		t.Fatal("layout-only confirmation changed execution")
	}
	waitingJoin := nodeState(t, s, "d")
	if waitingJoin.State != NodeWaiting || waitingJoin.Round != 1 || waitingJoin.RunID != "" || len(waitingJoin.InputRounds) > 0 {
		t.Fatalf("expected a join that never started: %+v", waitingJoin)
	}
	s, err = o.Rework(ctx, ws, doc, user, s.Version, "c", "Revise the independent testing branch")
	s = mustStatus(t, s, err)
	if !reflect.DeepEqual(released, nodeState(t, s, "b")) || nodeState(t, s, "c").Round != 2 {
		t.Fatalf("independent rework changed the released branch or lost the requested root: %+v", s.Nodes)
	}
	if join := nodeState(t, s, "d"); join.Round != waitingJoin.Round || join.DispatchEpoch <= waitingJoin.DispatchEpoch || join.State != NodeWaiting {
		t.Fatalf("unstarted join must retain its delivery round and invalidate old dispatch: %+v", join)
	}
	g.Nodes[2].Description = "Revise only the independent testing scope"
	current = f.request(t, "GET", "/references/"+id, nil, 200)
	updated = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(current), "graph": g}, 200)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(updated)}, 200)
	s, err = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, err)
	s, err = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	s = mustStatus(t, s, err)
	if !reflect.DeepEqual(released, nodeState(t, s, "b")) || nodeState(t, s, "c").Round != 2 || nodeState(t, s, "d").Round != 2 {
		t.Fatalf("independent replan affected manual ownership or missed managed descendants: %+v", s)
	}
}

func TestReleasedResultNeedsFreshReviewAfterUpstreamRework(t *testing.T) {
	f, o, id, g := releasedNodeFixture(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	setWorkflowIssueState(t, f, g, "a", "done")
	s, err := o.Reconcile(ctx, ws, doc)
	mustStatus(t, s, err)
	setWorkflowIssueState(t, f, g, "b", "done")
	setWorkflowIssueState(t, f, g, "c", "done")
	s, err = o.Reconcile(ctx, ws, doc)
	mustStatus(t, s, err)
	setWorkflowIssueState(t, f, g, "d", "done")
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	if s.State != ExecutionCompleted {
		t.Fatalf("fixture did not finish: %+v", s)
	}
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: doc})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: ws, ID: d.IssueID, Status: "done"})
	if err != nil {
		t.Fatal(err)
	}
	b := nodeState(t, s, "b")
	s, err = o.Rework(ctx, ws, doc, user, s.Version, "a", "Changed requirements")
	s = mustStatus(t, s, err)
	if nodeState(t, s, "b").DependencyAccepted || stringIn(nodeState(t, s, "b").AllowedActions, "accept") {
		t.Fatal("old manual result accepted before corrected input")
	}
	s, err = o.Reconcile(ctx, ws, doc)
	mustStatus(t, s, err)
	afterParent, err := f.q.GetIssue(ctx, parent.ID)
	if err != nil || afterParent.Status == "done" {
		t.Fatal("parent not reopened", err)
	}
	setWorkflowIssueState(t, f, g, "a", "done")
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	setWorkflowIssueState(t, f, g, "c", "done")
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	review := nodeState(t, s, "b")
	if review.IssueID != b.IssueID || review.State != NodeReleased || !stringIn(review.AllowedActions, "accept") || nodeState(t, s, "d").State != NodeWaiting {
		t.Fatalf("expected manual review: %+v", s.Nodes)
	}
	issue, err := f.q.GetIssue(ctx, uid(review.IssueID))
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.accept(ctx, ws, doc, user, s.Version, "b", review.Round, issue.Revision, &AcceptanceEvidence{Note: "Corrected input verified"})
	if err != nil {
		t.Fatal(err)
	}
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	accepted := nodeState(t, s, "b")
	if !accepted.DependencyAccepted || accepted.State != NodeReleased || accepted.AcceptanceEvidence == nil || accepted.AcceptanceEvidence.Note != "Corrected input verified" || nodeState(t, s, "d").State != NodeRunning {
		t.Fatalf("manual review not applied: %+v", s.Nodes)
	}
	after, err := f.q.GetIssue(ctx, issue.ID)
	if err != nil || !reflect.DeepEqual(issue, after) {
		t.Fatal("review rewrote manually held issue", err)
	}
}

func TestReleasedReviewAllowsNativeManualRedelivery(t *testing.T) {
	f, o, id, g := releasedNodeFixture(t)
	ctx := t.Context()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	setWorkflowIssueState(t, f, g, "b", "done")
	s, err := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, err)
	s, err = o.Rework(ctx, ws, doc, user, s.Version, "a", "Change the search scope")
	s = mustStatus(t, s, err)
	issue := nodeState(t, s, "b").IssueID
	nativeMemberStatus(t, f, issue, "in_progress")
	nativeMemberStatus(t, f, issue, "done")
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	if nodeState(t, s, "b").DependencyAccepted {
		t.Fatal("manual result bypassed upstream work")
	}
	setWorkflowIssueState(t, f, g, "a", "done")
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	if n := nodeState(t, s, "b"); !n.DependencyAccepted || n.State != NodeReleased || n.IssueID != issue {
		t.Fatalf("manual redelivery not recognized: %+v", n)
	}
}

func TestReleasedWorkContinuesDuringQueuedUpstreamRework(t *testing.T) {
	f, o, id, _ := releasedNodeFixture(t)
	ctx := t.Context()
	ws, doc := uid(f.ws), uid(id)
	s, err := o.Status(ctx, ws, doc)
	n := nodeState(t, mustStatus(t, s, err), "b")
	runtime := f.Runtime(t, "Manual review runtime")
	agent := f.Agent(t, "Manual review helper", runtime)
	task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": n.IssueID, "status": "running"})
	_, err = o.QueueWorkflowRework(ctx, ws, doc, uid(f.user), s.Version, "a", "Change scope")
	if err != nil {
		t.Fatal(err)
	}
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	if s.PlanUpdatePending || nodeState(t, s, "a").Round != 2 || nodeState(t, s, "b").State != NodeReleased {
		t.Fatalf("manual run blocked upstream rework: %+v", s.Nodes)
	}
	var status string
	if err := f.Pool.QueryRow(ctx, "SELECT status FROM agent_task_queue WHERE id=$1", task).Scan(&status); err != nil || status != "running" {
		t.Fatalf("manual run interrupted: %q, %v", status, err)
	}
}
