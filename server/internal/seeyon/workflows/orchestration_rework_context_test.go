package workflows

import (
	"context"
	"strings"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestReworkContextRetainsIndependentReasonsWithoutLeakingOldRounds(t *testing.T) {
	g := Graph{Nodes: []Node{{ID: "a"}, {ID: "b"}, {ID: "c"}}, Edges: []Edge{{ID: "ac", Source: "a", Target: "c", Kind: "dependency"}}}
	nodes := []db.SeeyonWorkflowNode{{NodeID: "a", Round: 2}, {NodeID: "b", Round: 1}, {NodeID: "c", Round: 2}}
	first := mergeWorkflowReworkContext("Current release goal", "", g, nodes, map[string][]string{"a": {"Fix pagination before filtering"}})
	nodes[1].Round = 2
	second := mergeWorkflowReworkContext("Latest release goal", first, g, nodes, map[string][]string{"b": {"Add accessibility coverage"}})
	a := dispatchWorkflowRequestContext(second, "a", 2)
	b := dispatchWorkflowRequestContext(second, "b", 2)
	c := dispatchWorkflowRequestContext(second, "c", 2)
	if !strings.Contains(a, "Fix pagination") || strings.Contains(a, "accessibility") {
		t.Fatal("independent request overwrote or leaked into A")
	}
	if !strings.Contains(b, "accessibility") || strings.Contains(b, "Fix pagination") {
		t.Fatal("A's instruction leaked into B")
	}
	if !strings.Contains(c, "Fix pagination") || strings.Contains(c, "accessibility") {
		t.Fatal("dependent C did not receive the corrected upstream input")
	}
	if got := dispatchWorkflowRequestContext(second, "a", 1); strings.Contains(got, "Fix pagination") || strings.Contains(got, reworkNotesStart) {
		t.Fatal("old round adopted a new correction")
	}
	nodes[0].Round = 3
	nodes[2].Round = 3
	third := mergeWorkflowReworkContext("Next release goal", second, g, nodes, map[string][]string{"a": {"Use the revised contract"}})
	a = dispatchWorkflowRequestContext(third, "a", 3)
	b = dispatchWorkflowRequestContext(third, "b", 2)
	if strings.Contains(a, "Fix pagination") || !strings.Contains(a, "revised contract") || !strings.Contains(b, "accessibility") {
		t.Fatal("a new round kept obsolete reasons or removed independent current work")
	}
	if strings.Count(third, reworkNotesStart) != 1 {
		t.Fatal("rework context grew duplicate metadata blocks")
	}
}

func TestStoredScalarReworkReasonSurvivesDirectAdoption(t *testing.T) {
	f, o, _, x, _ := setupPlanUpdate(t)
	ctx := context.Background()
	before, err := o.Status(ctx, uid(f.ws), f.document)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.QueueWorkflowRework(ctx, uid(f.ws), f.document, uid(f.user), before.Version, "work", "Preserve the already queued correction"); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE seeyon_workflow_operation SET payload=payload-'rework_reasons' WHERE document_id=$1 AND kind='replan' AND state='pending'", f.document)
	x.acknowledge = true
	for i := 0; i < 2; i++ {
		if err := o.advancePlanUpdate(ctx, uid(f.ws), f.document); err != nil {
			t.Fatal(err)
		}
	}
	execution, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dispatchWorkflowRequestContext(execution.RequestContext, "work", 2), "Preserve the already queued correction") {
		t.Fatal("upgrade discarded a stored rework request")
	}
}
