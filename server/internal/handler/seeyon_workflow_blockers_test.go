package handler

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestWorkflowMixedBlockerCycle(t *testing.T) {
	runManagedNativeIssueFlow(t, false, "mixed-blockers")
}

func checkMixedBlockers(t *testing.T, o *workflows.Orchestrator, doc db.SeeyonWorkflowDocument, nodes map[string]workflows.ExecutionNode) {
	t.Helper()
	_, asMember := addWorkflowTestMember(t, "plain")
	edit := func(issue, field, other string, status int) {
		t.Helper()
		req := asMember(withURLParam(newRequest(http.MethodPut, "/api/issues/"+issue, map[string]any{field: []string{other}}), "id", issue))
		res := testutil.Call(t, testHandler.UpdateIssue, req).Want(status)
		if status == 400 && res.Map()["error"] != workflows.ErrBlockerCycle.Error() {
			t.Fatalf("unexpected blocker error: %v", res.Map())
		}
	}
	first, design, review, tests := nodes["requirements"].IssueID, nodes["design"].IssueID, nodes["verification"].IssueID, nodes["tests"].IssueID
	edit(design, "blocked_by", review, 400)
	edit(first, "blocked_by", review, 400)
	external := blockerTestIssue(t, map[string]any{"status": "todo"})
	edit(external.ID, "blocked_by", review, 200)
	edit(design, "blocked_by", external.ID, 400)
	// A stage edit can create the opposite edge on an ordinary sibling.
	sibling := dbfx.Issue(t, "Ordinary sibling", testutil.Cols{"parent_issue_id": doc.IssueID, "project_id": doc.ProjectID, "stage": 2})
	edit(design, "blocked_by", sibling, 200)
	updateIssueForTest(t, review, map[string]any{"stage": 1}).Want(http.StatusBadRequest)
	edit(design, "remove_blocked_by", sibling, 200)
	edit(design, "blocked_by", tests, 200)
	// Reversing the write order must also catch a cycle. The new intermediate
	// step does not have an issue until the plan has actually been adopted.
	graph, err := workflows.DecodeGraph(doc.Graph)
	if err != nil {
		t.Fatal(err)
	}
	graph.Nodes = append(graph.Nodes,
		workflows.Node{ID: "bridge", Title: "Cross-check", Description: "Check evidence", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}},
		workflows.Node{ID: "linked", IssueID: sibling, Title: "Audit", Description: "Review evidence", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}},
	)
	graph.Edges = append(graph.Edges,
		workflows.Edge{ID: "adopt", Source: "design", Target: "linked", Kind: "dependency"},
		workflows.Edge{ID: "feedback", Source: "tests", Target: "design", Kind: "feedback", Label: "Needs changes"},
		workflows.Edge{ID: "to-bridge", Source: "design", Target: "bridge", Kind: "dependency"},
		workflows.Edge{ID: "from-bridge", Source: "bridge", Target: "tests", Kind: "dependency"},
	)
	router := chi.NewRouter()
	workflows.Register(router, testHandler.Queries, testHandler.TxStarter, nil)
	path := "/api/seeyon/workflows/references/" + uuidToString(doc.ID)
	var saved struct{ Version int }
	req := func(method, target string, body any) *http.Request {
		return withWorkspaceMemberContextFor(t, newRequest(method, target, body), testWorkspaceID, testUserID)
	}
	testutil.Call(t, router.ServeHTTP, req("PATCH", path, map[string]any{"version": doc.Version, "graph": graph})).Want(200).JSON(&saved)
	apply := func() *http.Request { return req("POST", path+"/apply", map[string]any{"version": saved.Version}) }
	var invalid struct{ Problems []workflows.Problem }
	testutil.Call(t, router.ServeHTTP, apply()).Want(422).JSON(&invalid)
	if len(invalid.Problems) != 1 || invalid.Problems[0].Code != "dependency_cycle" {
		t.Fatalf("want dependency cycle, got %+v", invalid)
	}
	edit(design, "remove_blocked_by", tests, 200)
	// The draft alone must not change what the current issue can wait on.
	edit(design, "blocked_by", sibling, 200)
	testutil.Call(t, router.ServeHTTP, apply()).Want(422)
	edit(design, "remove_blocked_by", sibling, 200)
	testutil.Call(t, router.ServeHTTP, apply()).Want(200)
	edit(design, "blocked_by", sibling, 400)
	edit(design, "blocked_by", tests, 400)
	updateIssueForTest(t, first, map[string]any{"status": "done"}).Want(200)
	result, err := o.Reconcile(t.Context(), doc.WorkspaceID, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range result.Nodes {
		if n.NodeID == "design" && n.IssueID == design && n.State == "running" {
			return
		}
	}
	t.Fatal("design should run on the original issue once its prerequisite is accepted")
}
