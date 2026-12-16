package workflows

import (
	"github.com/multica-ai/multica/server/internal/testutil"
	"testing"
)

func TestReferenceIssueLinksAreUniqueChildrenOfParent(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parent := f.Issue(t, "Parent")
	child := f.Issue(t, "Child", testutil.Cols{"parent_issue_id": parent})
	other := f.Issue(t, "Unrelated")
	for _, invalid := range []string{parent, other} {
		g := f.graph()
		g.Nodes[0].IssueID = invalid
		f.request(t, "POST", "/references", map[string]any{"name": "Invalid", "graph": g, "issue_id": parent}, 422)
	}
	g := f.graph()
	g.Nodes[0].IssueID = child
	f.request(t, "POST", "/references", map[string]any{"name": "Unbound", "graph": g}, 422)
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Valid", "graph": g, "issue_id": parent}, 201)
	id := ref["id"].(string)
	g.Nodes[1].IssueID = child
	f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "graph": g}, 422)
	g.Nodes[1].IssueID = other
	f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "graph": g}, 422)
	current := f.request(t, "GET", "/references/"+id, nil, 200)
	if version(current) != version(ref) {
		t.Fatal("rejected repair changed the document")
	}
	g.Nodes[1].IssueID = f.Issue(t, "Second", testutil.Cols{"parent_issue_id": parent})
	ref = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(ref), "graph": g}, 200)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(ref)}, 200)
}
