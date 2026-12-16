package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Exercise the native write receipt and the fact-based reconciliation together.
// The author of a done write is material: a member chose completion, while an
// executor may only report its own result for business review.
func TestDeliveryGateActorStatusMatrix(t *testing.T) {
	for _, actor := range []string{"member", "agent", "squad"} {
		for _, gate := range []bool{false, true} {
			for _, target := range []string{"in_review", "done"} {
				t.Run(fmt.Sprintf("%s/gate=%t/%s", actor, gate, target), func(t *testing.T) {
					f := setupManagedGuard(t)
					ctx := context.Background()
					assignee := Assignee{Type: actor, ID: f.user}
					if actor == "agent" {
						assignee.ID = str(f.agent)
					} else if actor == "squad" {
						assignee.ID = f.Squad(t, "Address book implementation", str(f.agent))
					}
					g := configureCollaborationNode(t, f, assignee, NodeRunning, "in_progress")
					g.Nodes[0].RequiresConfirmation = gate
					raw, err := json.Marshal(g)
					if err != nil {
						t.Fatal(err)
					}
					f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", f.document, raw)
					f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1", f.document, raw)
					f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", f.document, raw, SemanticPlanHash(uid(f.project), g))
					current, err := f.q.GetIssue(ctx, f.issue)
					if err != nil {
						t.Fatal(err)
					}
					var source pgtype.UUID
					if actor != "member" {
						cols := testutil.Cols{"runtime_id": str(f.runtime), "issue_id": str(f.issue), "status": "running"}
						if actor == "squad" {
							cols["squad_id"] = assignee.ID
							cols["is_leader_task"] = true
						}
						source = uid(f.Task(t, str(f.agent), cols))
						if err = f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1, TaskID: source}); err != nil {
							t.Fatal(err)
						}
					}
					f.Exec(t, "UPDATE seeyon_workflow_node SET run_id=$2,dispatched_issue_revision=$3 WHERE document_id=$1 AND node_id='work'", f.document, source, current.Revision)
					p := db.UpdateIssueParams{ID: f.issue, ProjectID: current.ProjectID, ParentIssueID: current.ParentIssueID, AssigneeType: current.AssigneeType, AssigneeID: current.AssigneeID, Status: pgtype.Text{String: target, Valid: true}, SourceTaskID: source}
					if err = GuardManagedIssueUpdate(ctx, f.q, current, p); err != nil {
						t.Fatal(err)
					}
					delivered, err := f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: uid(f.ws), ID: f.issue, Status: target, SourceTaskID: source})
					if err != nil {
						t.Fatal(err)
					}
					if err = RecordManagedIssueUpdate(ctx, f.q, delivered, source, true); err != nil {
						t.Fatal(err)
					}
					if source.Valid {
						f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", source)
					}
					nodes, err := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
					if err != nil {
						t.Fatal(err)
					}
					if _, err = refreshExecutionNodes(ctx, f.q, g, nodes); err != nil {
						t.Fatal(err)
					}
					want := NodeReview
					if actor == "member" && target == "done" {
						want = NodeAccepted
					}
					if got := nodes[0]; got.State != want || got.Round != 1 {
						t.Fatalf("actor=%s gate=%t target=%s: got %+v", actor, gate, target, got)
					}
				})
			}
		}
	}
}

// Each selection is tested with a real operation ledger. A feedback edge can
// never be interpreted as another prerequisite or as an automatic loop.
func TestThreePredecessorJoinMatrix(t *testing.T) {
	for mask := 0; mask < 8; mask++ {
		t.Run(fmt.Sprintf("%03b", mask), func(t *testing.T) {
			f, o, id, g, _ := setupOrchestration(t)
			ctx := context.Background()
			ws, doc := uid(f.ws), uid(id)
			g.Edges = []Edge{{ID: "ad", Source: "a", Target: "d", Kind: "dependency"}, {ID: "bd", Source: "b", Target: "d", Kind: "dependency"}, {ID: "cd", Source: "c", Target: "d", Kind: "dependency"}, {ID: "da", Source: "d", Target: "a", Kind: "feedback", Label: "Fix the search scope"}}
			setupMatrixGraph(t, f, o, id, g)
			for i, n := range []string{"a", "b", "c"} {
				if mask&(1<<i) != 0 {
					setWorkflowIssueState(t, f, g, n, "done")
				}
			}
			s, err := o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			n := nodeState(t, s, "d")
			if (n.State == NodeRunning) != (mask == 7) {
				t.Fatalf("subset %03b: join state %s", mask, n.State)
			}
			if _, err = o.Reconcile(ctx, ws, doc); err != nil {
				t.Fatal(err)
			}
			expect := 0
			if mask == 7 {
				expect = 1
			}
			if got := f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id='d' AND kind='start' AND state='completed'", doc); got != expect {
				t.Fatalf("join starts=%d want=%d", got, expect)
			}
		})
	}
}

func setupMatrixGraph(t *testing.T, f *apiFixture, o *Orchestrator, id string, g Graph) ExecutionStatus {
	t.Helper()
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	d := mustWorkflow(t, f.q, f.ws, doc)
	p := "/references/" + id
	updated := f.request(t, "PATCH", p, map[string]any{"version": d.Version, "graph": g}, 200)
	f.request(t, "POST", p+"/apply", map[string]any{"version": version(updated)}, 200)
	s, err := o.Status(ctx, ws, doc)
	s = mustStatus(t, s, err)
	_, err = o.Confirm(ctx, ws, doc, user, s.PlanHash, false)
	if err != nil {
		t.Fatal(err)
	}
	s, err = o.Reconcile(ctx, ws, doc)
	return mustStatus(t, s, err)
}

func TestExplicitReworkKeepsUnstartedDescendantRound(t *testing.T) {
	for _, run := range []struct {
		queued  bool
		history string
	}{{false, "current"}, {true, "current"}, {false, "older"}, {true, "missing"}} {
		t.Run(fmt.Sprintf("queued=%t/%s", run.queued, run.history), func(t *testing.T) {
			f, o, id, g, _ := setupOrchestration(t)
			ctx := context.Background()
			ws, doc, user := uid(f.ws), uid(id), uid(f.user)
			parent := mustWorkflow(t, f.q, f.ws, doc).IssueID
			extra := f.Issue(t, "Independent approval", testutil.Cols{"parent_issue_id": str(parent), "assignee_type": "member", "assignee_id": f.user, "status": "backlog"})
			g.Nodes = append(g.Nodes, Node{ID: "x", Title: "Independent approval", Description: "Confirm scope", Assignee: &Assignee{Type: "member", ID: f.user}, IssueID: extra})
			g.Edges = append(g.Edges, Edge{ID: "xc", Source: "x", Target: "c", Kind: "dependency"})
			setupMatrixGraph(t, f, o, id, g)
			setWorkflowIssueState(t, f, g, "a", "done")
			s, err := o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			if nodeState(t, s, "b").InputRounds["a"] != 1 || nodeState(t, s, "c").State != NodeWaiting || nodeState(t, s, "d").State != NodeWaiting {
				t.Fatal("fixture lacks a started branch, waiting branch, and waiting join")
			}
			rootRound := int32(1)
			switch run.history {
			case "older":
				// Keep B's original work on A1 while A is reopened then
				// accepted on round two. A later explicit rework still covers B.
				source := nodeState(t, s, "a")
				nativeMemberStatus(t, f, source.IssueID, "in_progress")
				s, err = o.Reconcile(ctx, ws, doc)
				s = mustStatus(t, s, err)
				nativeMemberStatus(t, f, source.IssueID, "done")
				s, err = o.Reconcile(ctx, ws, doc)
				s = mustStatus(t, s, err)
				rootRound = 2
				if nodeState(t, s, "a").Round != rootRound || nodeState(t, s, "b").InputRounds["a"] != 1 {
					t.Fatal("ordinary reopen lost already consumed version")
				}
			case "missing":
				// Historical assigned work may predate consumption snapshots.
				f.Exec(t, "UPDATE seeyon_workflow_node SET input_rounds='{}' WHERE document_id=$1 AND node_id='b'", doc)
				s, err = o.Status(ctx, ws, doc)
				s = mustStatus(t, s, err)
			}
			for key, want := range map[string]bool{"b": true, "c": false, "d": false} {
				hint := nodeState(t, s, key).ReworkRestartsRound
				if hint == nil || *hint != want {
					t.Fatalf("%s impact projection = %v, want %v", key, hint, want)
				}
			}
			firstC := nodeState(t, s, "c")
			if run.queued {
				_, err = o.QueueWorkflowRework(ctx, ws, doc, user, s.Version, "a", "Recheck authorized departments")
				if err == nil {
					err = o.advancePlanUpdate(ctx, ws, doc)
				}
			} else {
				_, err = o.Rework(ctx, ws, doc, user, s.Version, "a", "Recheck authorized departments")
			}
			if err != nil {
				t.Fatal(err)
			}
			s, err = o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			for id, want := range map[string]int32{"a": rootRound + 1, "b": 2, "c": 1, "d": 1, "x": 1} {
				if n := nodeState(t, s, id); n.Round != want {
					t.Errorf("%s round=%d want %d; untouched work should remain on its first delivery", id, n.Round, want)
				}
			}
			nc := nodeState(t, s, "c")
			if nc.IssueID != firstC.IssueID || nc.DispatchEpoch <= firstC.DispatchEpoch {
				t.Fatalf("unstarted child lost identity or retained old dispatch authority: %+v", nc)
			}
			if n := nodeState(t, s, "b"); n.State != NodeWaiting {
				t.Fatal("already-started downstream did not wait for the revised input")
			}
			setWorkflowIssueState(t, f, g, "a", "done")
			setWorkflowIssueState(t, f, g, "x", "done")
			s, err = o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			if nodeState(t, s, "b").InputRounds["a"] != rootRound+1 || nodeState(t, s, "c").InputRounds["a"] != rootRound+1 || nodeState(t, s, "d").State != NodeWaiting {
				t.Fatal("downstream dispatched with wrong revision or join advanced early")
			}
			setWorkflowIssueState(t, f, g, "b", "done")
			setWorkflowIssueState(t, f, g, "c", "done")
			s, err = o.Reconcile(ctx, ws, doc)
			s = mustStatus(t, s, err)
			if n := nodeState(t, s, "d"); n.State != NodeRunning || n.Round != 1 {
				t.Fatalf("join didn't start its original delivery after both branches: %+v", n)
			}
		})
	}
}

func TestReviewActionTracksPrerequisiteWithoutHidingExplicitCompletion(t *testing.T) {
	f, o, id, g, _ := setupOrchestration(t)
	ctx := context.Background()
	ws, doc, user := uid(f.ws), uid(id), uid(f.user)
	setupMatrixGraph(t, f, o, id, g)
	setWorkflowIssueState(t, f, g, "a", "done")
	s, err := o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	setWorkflowIssueState(t, f, g, "b", "in_review")
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	source, child := nodeState(t, s, "a"), nodeState(t, s, "b")
	if !containsString(child.AllowedActions, OperationAccept) {
		t.Fatal("eligible review isn't available")
	}
	nativeMemberStatus(t, f, source.IssueID, "in_progress")
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	child = nodeState(t, s, "b")
	if child.State != NodeReview || child.Round != 1 {
		t.Fatalf("ordinary reopen invalidated the active downstream review: %+v", child)
	}
	record, err := f.q.GetIssue(ctx, uid(child.IssueID))
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Accept(ctx, ws, doc, user, s.Version, "b", child.Round, record.Revision)
	guardCode(t, err, "workflow_inputs_stale")
	if containsString(child.AllowedActions, OperationAccept) {
		t.Error("formal acceptance is offered even though the identical command rejects the inputs")
	}
	nativeMemberStatus(t, f, child.IssueID, "done")
	s, err = o.Reconcile(ctx, ws, doc)
	s = mustStatus(t, s, err)
	if nodeState(t, s, "b").State != NodeAccepted || nodeState(t, s, "a").State == NodeAccepted {
		t.Fatal("explicit member completion should affect only the selected node")
	}
}

func nativeMemberStatus(t *testing.T, f *apiFixture, id, target string) {
	t.Helper()
	ctx := WithIssueGuardContext(context.Background())
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := f.q.WithTx(tx)
	issue, err := q.GetIssue(ctx, uid(id))
	if err != nil {
		t.Fatal(err)
	}
	p := db.UpdateIssueParams{ID: issue.ID, ProjectID: issue.ProjectID, ParentIssueID: issue.ParentIssueID, AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID, Status: pgtype.Text{String: target, Valid: true}}
	if err := GuardIssueUpdate(ctx, q, p); err != nil {
		t.Fatal(err)
	}
	updated, err := q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: issue.WorkspaceID, ID: issue.ID, Status: target})
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordManagedIssueUpdate(ctx, q, updated, pgtype.UUID{}, true); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}
