package workflows

import (
	"testing"
)

func TestLibraryPinsSelectedPublishedTemplateAndPreservesEdits(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	doc := f.request(t, "POST", "/templates", map[string]any{"name": "通讯录研发", "graph": f.graph()}, 201)
	id := doc["id"].(string)
	doc = f.request(t, "POST", "/templates/"+id+"/publish", map[string]any{"version": version(doc)}, 200)
	first := doc["active_revision"]
	doc = f.request(t, "PATCH", "/templates/"+id, map[string]any{"version": version(doc), "name": "通讯录研发新版"}, 200)
	doc = f.request(t, "POST", "/templates/"+id+"/publish", map[string]any{"version": version(doc)}, 200)
	if doc["active_revision"] == first {
		t.Fatal("fixture did not publish another version")
	}
	edits := f.graph()
	edits.Nodes[0].Title = "核实范围及分支"
	ref := f.request(t, "POST", "/references", map[string]any{"template_id": id, "template_revision": first, "graph": edits}, 201)
	if ref["source_template_revision"] != first || ref["name"] != "通讯录研发" || ref["graph"].(map[string]any)["nodes"].([]any)[0].(map[string]any)["title"] != edits.Nodes[0].Title {
		t.Fatalf("selected revision or local edits lost: %v", ref)
	}
	legacy := f.request(t, "POST", "/references", map[string]any{"template_id": id, "graph": edits}, 201)
	if legacy["source_template_revision"] != nil {
		t.Fatal("legacy explicit graph got a guessed source revision")
	}
	f.request(t, "POST", "/references", map[string]any{"template_id": id, "template_revision": 99999}, 404)
	f.request(t, "POST", "/templates/"+id+"/unpublish", map[string]any{"version": version(doc)}, 200)
	f.request(t, "POST", "/references", map[string]any{"template_id": id, "template_revision": first}, 404)
	existing := f.request(t, "GET", "/references/"+ref["id"].(string), nil, 200)
	if existing["source_template_revision"] != first {
		t.Fatal("withdrawal rewrote an existing workflow")
	}

}

func TestLibraryListsAccessibleExecutionsAndOwnReviewNodes(t *testing.T) {
	f := setupNodeAcceptance(t)
	list := func(view, user string) []any {
		t.Helper()
		return f.request(t, "GET", "/library?view="+view, nil, 200, "X-User-ID", user)["items"].([]any)
	}
	runs := list("runs", f.colleague)
	if len(runs) != 1 || runs[0].(map[string]any)["document_id"] != f.document {
		t.Fatalf("root executions %v", runs)
	}
	mine := list("mine", f.nodeOwner)
	if len(mine) != 1 || mine[0].(map[string]any)["issue_id"] != f.graph.Nodes[0].IssueID {
		t.Fatalf("own review %v", mine)
	}
	if out := list("mine", f.colleague); len(out) != 0 {
		t.Fatalf("other member's reviews shown %v", out)
	}
	if rows := list("assigned", f.nodeOwner); len(rows) != 1 || rows[0].(map[string]any)["issue_id"] != f.graph.Nodes[0].IssueID {
		t.Fatalf("owner queue %v", rows)
	}
	if rows := list("assigned", f.colleague); len(rows) != 0 {
		t.Fatalf("colleague queue %v", rows)
	}
	if rows := list("decisions", f.colleague); len(rows) != 1 {
		t.Fatalf("team queue %v", rows)
	}
	f.Exec(t, "UPDATE seeyon_workflow_node SET reason='workflow_acceptance_pending' WHERE document_id=$1 AND node_id='a'", f.document)
	if rows := list("decisions", f.colleague); len(rows) != 0 {
		t.Fatalf("submitted acceptance still actionable %v", rows)
	}
	f.Exec(t, "UPDATE seeyon_workflow_node SET reason='', state='blocked',status_disposition='deferred' WHERE document_id=$1 AND node_id='a'", f.document)
	if rows := list("assigned", f.nodeOwner); len(rows) != 1 {
		t.Fatalf("deferred delivery missing %v", rows)
	}
	other := f.Workspace(t, "Other library", "other-"+f.ws)
	f.Member(t, other, f.user, "member")
	for _, view := range []string{"runs", "decisions", "assigned"} {
		out := f.request(t, "GET", "/library?view="+view, nil, 200, "X-Test-Workspace", other)
		if len(out["items"].([]any)) != 0 {
			t.Fatal("another workspace's run leaked")
		}
	}
}
