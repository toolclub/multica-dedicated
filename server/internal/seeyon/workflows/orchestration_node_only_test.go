package workflows

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestNodeOnlyReworkKeepsConsumedRounds(t *testing.T) {
	f, o, id, g, executor := setupOrchestration(t)
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, executor)
	ctx := t.Context()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	reconcile := func() ExecutionStatus {
		t.Helper()
		status, err := o.Reconcile(ctx, ws, doc)
		return mustStatus(t, status, err)
	}
	setupMatrixGraph(t, f, o, id, g)
	setWorkflowIssueState(t, f, g, "a", "done")
	reconcile()
	setWorkflowIssueState(t, f, g, "b", "done")
	setWorkflowIssueState(t, f, g, "c", "in_review")
	s := reconcile()
	b, c := nodeState(t, s, "b"), nodeState(t, s, "c")
	if b.State != NodeAccepted || c.State != NodeReview || b.InputRounds["a"] != 1 || c.InputRounds["a"] != 1 {
		t.Fatal("missing parallel deliveries")
	}
	path := "/references/" + id + "/execution/rework"
	body := map[string]any{"version": s.Version, "node_id": "a", "node_only": true, "reason": "Recheck scoped departments"}
	f.request(t, "POST", path, body, 200)
	f.request(t, "POST", path, body, 200)
	s = reconcile()
	a := nodeState(t, s, "a")
	if a.Round != 2 || a.RetainedFromRound != 1 || a.State != NodeRunning || !reflect.DeepEqual(b, nodeState(t, s, "b")) || !reflect.DeepEqual(c, nodeState(t, s, "c")) {
		t.Fatalf("changed another delivery or lost review actions: %+v", s.Nodes)
	}
	f.request(t, "POST", path, map[string]any{"version": s.Version, "node_id": "a", "amendment": true, "round": a.Round, "dispatch_epoch": a.DispatchEpoch, "reason": "Also check inactive departments"}, 200)
	s = reconcile()
	if len(nodeState(t, s, "a").ReworkRequests) != 2 || !reflect.DeepEqual(b, nodeState(t, s, "b")) || !reflect.DeepEqual(c, nodeState(t, s, "c")) {
		t.Fatalf("amendment leaked across scope: %+v", s.Nodes)
	}
	managed, err := f.q.SeeyonWorkflowNodeForIssue(ctx, db.SeeyonWorkflowNodeForIssueParams{WorkspaceID: ws, IssueID: uid(c.IssueID)})
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: doc})
	if err != nil {
		t.Fatal(err)
	}
	if err = validateManagedDependencies(ctx, f.q, g, nodes, managed); err != nil {
		t.Fatal("existing worker lost its input", err)
	}
	record, err := f.q.GetIssue(ctx, uid(c.IssueID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.Accept(ctx, ws, doc, user, s.Version, "c", c.Round, record.Revision); err != nil {
		t.Fatal("review no longer actionable", err)
	}
	setWorkflowIssueState(t, f, g, "a", "done")
	s = reconcile()
	if n := nodeState(t, s, "d"); n.State != NodeRunning || n.Round != 1 || n.InputRounds["b"] != 1 || n.InputRounds["c"] != 1 {
		t.Fatalf("join stuck on old input rounds: %+v", s.Nodes)
	}
	setWorkflowIssueState(t, f, g, "d", "done")
	s = reconcile()
	if s.State != ExecutionCompleted {
		t.Fatalf("state=%s", s.State)
	}
	f.request(t, "POST", path, map[string]any{"version": s.Version, "node_id": "a", "node_only": true, "reason": "Check the final example"}, 200)
	s = reconcile()
	if n := nodeState(t, s, "a"); n.Round != 3 || n.RetainedFromRound != 1 || n.IssueID != a.IssueID {
		t.Fatalf("bad repeat: %+v", n)
	}
	setWorkflowIssueState(t, f, g, "a", "done")
	s = reconcile()
	if s.State != ExecutionCompleted || !reflect.DeepEqual(b, nodeState(t, s, "b")) {
		t.Fatalf("multiple reworks lost the first accepted input: %+v", s.Nodes)
	}
	f.request(t, "POST", path, map[string]any{"version": s.Version, "node_id": "a", "reason": "Now rerun dependent deliveries"}, 200)
	s = reconcile()
	if n := nodeState(t, s, "a"); n.RetainedFromRound != 0 {
		t.Fatal("ordinary rework still preserves stale inputs")
	}
	for _, key := range []string{"b", "c", "d"} {
		if n := nodeState(t, s, key); n.Round != 2 || n.State != NodeWaiting || len(n.ReworkRequests) != 1 {
			t.Fatalf("normal rework lost: %+v", n)
		}
	}
}

func TestNodeOnlyReworkWaitsForFreshInputWithoutReopeningManualTask(t *testing.T) {
	f, o, id, g := releasedNodeFixture(t)
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, o.Executor)
	ctx := t.Context()
	ws, doc := uid(f.ws), uid(id)
	setWorkflowIssueState(t, f, g, "b", "done")
	s, err := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	manual := nodeState(t, s, "b")
	child := nodeState(t, s, "c")
	f.request(t, "POST", "/references/"+id+"/execution/rework", map[string]any{"version": s.Version, "node_id": "a", "node_only": true, "reason": "Revise only this design"}, 200)
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	if n := nodeState(t, s, "b"); n.State != NodeReleased || n.Round != manual.Round || n.IssueID != manual.IssueID || n.Reason != manual.Reason || len(n.ReworkRequests) != 0 {
		t.Fatalf("manual delivery changed: %+v", n)
	}
	if n := nodeState(t, s, "c"); n.State != NodeWaiting || n.Round != child.Round || n.DispatchEpoch != child.DispatchEpoch || len(n.ReworkRequests) != 0 {
		t.Fatalf("unstarted consumer unexpectedly changed: %+v", n)
	}
	setWorkflowIssueState(t, f, g, "a", "done")
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	if n := nodeState(t, s, "c"); n.State != NodeRunning || n.InputRounds["a"] != 2 || !nodeState(t, s, "b").DependencyAccepted {
		t.Fatalf("fresh delivery not consumed or manual acceptance lost: %+v", s.Nodes)
	}
}

func TestNodeOnlyReworkQueuedStopsOnlyRequestedRun(t *testing.T) {
	for _, reduced := range []bool{false, true} {
		t.Run(map[bool]string{true: "changed_preview", false: "explicit"}[reduced], func(t *testing.T) {
			checkQueuedNodeOnly(t, reduced)
		})
	}
}

func checkQueuedNodeOnly(t *testing.T, reduced bool) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	ctx := t.Context()
	f, o, g, x, primary := setupPlanUpdate(t)
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, x)
	ws, doc := uid(f.ws), f.document
	g.Edges = append(g.Edges, Edge{ID: "work-review", Source: "work", Target: "review", Kind: "dependency"})
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", doc, raw)
	f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1", doc, raw)
	f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", doc, raw, SemanticPlanHash(uid(f.project), g))
	f.Exec(t, "UPDATE seeyon_workflow_node SET state='waiting' WHERE document_id=$1 AND node_id='review'", doc)
	s, err := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, err)
	before := nodeState(t, s, "review")
	path := "/references/" + str(doc) + "/execution/rework"
	body := map[string]any{"version": s.Version, "node_id": "work", "node_only": !reduced, "reason": "Correct the search scope"}
	if reduced {
		body["observed_downstream_ids"] = []string{}
	}
	receipt := f.request(t, "POST", path, body, 200)
	if (receipt["rework_scope_reduced"] == true) != reduced {
		t.Fatalf("unexpected queued feedback: %v", receipt["rework_scope_reduced"])
	}
	if err = o.advancePlanUpdate(ctx, ws, doc); err != nil {
		t.Fatal(err)
	}
	if len(x.cancelled) != 1 || x.cancelled[0] != primary {
		t.Fatalf("unexpected stops: %v", x.cancelled)
	}
	f.request(t, "POST", path, map[string]any{"version": s.Version, "node_id": "work", "amendment": true, "round": 1, "dispatch_epoch": 1, "reason": "Test disabled departments"}, 200)
	g.Description = "Keep the same scope while a run stops"
	applyPlanUpdate(t, f, g)
	_, update, pending, err := pendingPlanUpdate(ctx, f.q, ws, doc)
	if err != nil || !pending || !reflect.DeepEqual(update.Affected, []string{"work"}) || !reflect.DeepEqual(update.Restart, []string{"work"}) || len(update.ReworkReasons["work"]) != 2 {
		t.Fatalf("stop/adoption widened scope: %+v, %v", update, err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET ldap_stop_ack_at=now() WHERE id=$1", primary)
	if err = o.advancePlanUpdate(ctx, ws, doc); err != nil {
		t.Fatal(err)
	}
	s, err = o.Status(ctx, ws, doc)
	s = mustStatus(t, s, err)
	if n := nodeState(t, s, "work"); n.Round != 2 || n.RunID != "" || len(n.ReworkRequests) != 2 || !reflect.DeepEqual(before, nodeState(t, s, "review")) {
		t.Fatalf("queued request lost or changed the successor: %+v", s.Nodes)
	}
}

func TestNodeOnlyReworkPreservesEarlierCorrectionsForExistingWork(t *testing.T) {
	g := Graph{Nodes: []Node{{ID: "a"}, {ID: "b"}}, Edges: []Edge{{Source: "a", Target: "b", Kind: "dependency"}}}
	nodes := []db.SeeyonWorkflowNode{{NodeID: "a", Round: 2}, {NodeID: "b", Round: 2}}
	first := mergeWorkflowReworkContext("Scope", "", g, nodes, map[string][]string{"a": {"Recheck both API and UI"}})
	nodes[0].Round = 3
	nodes[0].RetainedFromRound = 2
	second := mergeWorkflowReworkContext(first, first, g, nodes, map[string][]string{"a": {"Revise API documentation only"}})
	second = mergeWorkflowReworkContext(second, second, g, nodes, map[string][]string{"a": {"Include a sample request"}})
	_, notes := splitWorkflowReworkContext(second)
	if got := nodeReworkRequests(notes, "b", 2); !reflect.DeepEqual(got, []string{"Recheck both API and UI"}) {
		t.Fatalf("lost earlier downstream work: %v", got)
	}
	if got := nodeReworkRequests(notes, "a", 3); !reflect.DeepEqual(got, []string{"Revise API documentation only", "Include a sample request"}) {
		t.Fatalf("incorrect current requests: %v", got)
	}
	if got := dispatchWorkflowRequestContext(second, "b", 2); !strings.Contains(got, "Recheck both API and UI") || strings.Contains(got, "API documentation") {
		t.Fatalf("wrong downstream brief: %s", got)
	}
}

func TestNodeOnlyReworkDiscardsUnsentStaleStarts(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(map[bool]string{true: "queued", false: "direct"}[queued], func(t *testing.T) {
			f, o, id, g := confirmedFixture(t)
			ctx := t.Context()
			ws, doc := uid(f.ws), uid(id)
			s, err := o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			setWorkflowIssueState(t, f, g, "a", "done")
			op, err := o.prepare(ctx, ws, doc)
			if err != nil || op == nil || op.NodeID != "b" || op.Kind != OperationStart {
				t.Fatalf("missing initial claim: %+v %v", op, err)
			}
			// A pre-dispatch error leaves a retryable start for A1. C has no intent yet.
			f.Exec(t, "UPDATE seeyon_workflow_operation SET state='failed',lease_until=NULL WHERE document_id=$1 AND operation_key=$2", doc, op.OperationKey)
			request := o.Rework
			if queued {
				request = o.QueueWorkflowRework
			}
			scoped := context.WithValue(ctx, nodeCommandObservationKey{}, nodeCommandObservation{nodeOnly: true})
			if _, err = request(scoped, ws, doc, uid(f.user), s.Version, "a", "Recheck a sample query"); err != nil {
				t.Fatal(err)
			}
			if queued {
				// Until adoption, the old source still looks accepted. Neither the
				// failed intent nor a new start should bypass the pending correction.
				if claimed, err := o.prepare(ctx, ws, doc); err != nil || claimed != nil {
					t.Fatalf("started on the old input: %+v %v", claimed, err)
				}
			}
			s, err = o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			if nodeState(t, s, "b").State != NodeWaiting || nodeState(t, s, "c").State != NodeWaiting {
				t.Fatalf("released children before fresh acceptance: %+v", s.Nodes)
			}
			setWorkflowIssueState(t, f, g, "a", "done")
			s, err = o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			for _, id := range []string{"b", "c"} {
				if n := nodeState(t, s, id); n.State != NodeRunning || n.Round != 1 || n.InputRounds["a"] != 2 {
					t.Fatalf("wrong delivery after upstream acceptance: %+v", n)
				}
			}
		})
	}
}

func TestReviewAfterReopenKeepsConsumedInputs(t *testing.T) {
	for _, again := range []bool{false, true} {
		t.Run(map[bool]string{false: "reopen", true: "reopen_then_node_only"}[again], func(t *testing.T) {
			f, o, id, g, executor := setupOrchestration(t)
			RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, executor)
			ctx := t.Context()
			ws, doc, user := uid(f.ws), uid(id), uid(f.user)
			step := func() ExecutionStatus { t.Helper(); s, e := o.Reconcile(ctx, ws, doc); return mustStatus(t, s, e) }
			setupMatrixGraph(t, f, o, id, g)
			setWorkflowIssueState(t, f, g, "a", "done")
			a := nodeState(t, step(), "a")
			setWorkflowIssueState(t, f, g, "b", "done")
			setWorkflowIssueState(t, f, g, "c", "in_review")
			step()
			nativeMemberStatus(t, f, a.IssueID, "in_progress")
			step()
			nativeMemberStatus(t, f, a.IssueID, "done")
			s := step()
			if again {
				f.request(t, "POST", "/references/"+id+"/execution/rework", map[string]any{"version": s.Version, "node_id": "a", "node_only": true, "reason": "Recheck scope only"}, 200)
				s = step()
				if !containsString(nodeState(t, s, "c").AllowedActions, OperationAccept) {
					t.Fatal("lost review permission on the retained delivery")
				}
				setWorkflowIssueState(t, f, g, "a", "done")
				s = step()
			}
			c := nodeState(t, s, "c")
			rec, err := f.q.GetIssue(ctx, uid(c.IssueID))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = o.Accept(ctx, ws, doc, user, s.Version, "c", c.Round, rec.Revision); err != nil {
				t.Fatal(err)
			}
			s = step()
			if n := nodeState(t, s, "d"); n.State != NodeRunning || n.Round != 1 {
				t.Fatalf("join did not start: %s %s", n.State, n.Reason)
			}
			for _, key := range []string{"b", "c"} {
				n := nodeState(t, s, key)
				if n.State != NodeAccepted || n.InputRounds["a"] != 1 || n.Round != 1 {
					t.Fatalf("replaced accepted delivery: %+v", n)
				}
			}
		})
	}
}

func TestObservedReworkNeverResetsUnseenChildren(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seen    []string
		reduced bool
	}{
		{"old clients", nil, false}, {"all previewed", []string{"b", "c", "d"}, false}, {"new dependency", []string{"b", "c"}, true}, {"new branch", []string{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, o, id, g, x := setupOrchestration(t)
			RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, x)
			ws, doc := uid(f.ws), uid(id)
			setupMatrixGraph(t, f, o, id, g)
			setWorkflowIssueState(t, f, g, "a", "done")
			before, err := o.Reconcile(t.Context(), ws, doc)
			before = mustStatus(t, before, err)
			body := map[string]any{"version": before.Version, "node_id": "a", "reason": "Correct the scope"}
			if tc.seen != nil {
				body["observed_downstream_ids"] = tc.seen
			}
			reply := f.request(t, "POST", "/references/"+id+"/execution/rework", body, 200)
			if (reply["rework_scope_reduced"] == true) != tc.reduced {
				t.Fatalf("wrong scope feedback: %v", reply["rework_scope_reduced"])
			}
			after, err := o.Reconcile(t.Context(), ws, doc)
			after = mustStatus(t, after, err)
			if nodeState(t, after, "a").Round != 2 {
				t.Fatal("requested root not restarted")
			}
			for _, id := range []string{"b", "c"} {
				n := nodeState(t, after, id)
				if tc.reduced && !reflect.DeepEqual(n, nodeState(t, before, id)) || !tc.reduced && (n.Round != 2 || n.State != NodeWaiting) {
					t.Fatalf("unexpected child: %+v", n)
				}
			}
		})
	}
}
