package workflows

import (
	"fmt"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"testing"
)

func BenchmarkWorkflowReadiness200Nodes(b *testing.B) {
	g := Graph{}
	nodes := []db.SeeyonWorkflowNode{}
	for i := 0; i < 200; i++ {
		id := fmt.Sprint(i)
		g.Nodes = append(g.Nodes, Node{ID: id})
		nodes = append(nodes, db.SeeyonWorkflowNode{NodeID: id, Round: 1, State: "accepted", InputRounds: []byte("{}")})
		if i > 0 {
			g.Edges = append(g.Edges, Edge{Source: fmt.Sprint(i - 1), Target: id, Kind: "dependency"})
		}
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		index := indexDependencies(g, nodes)
		for _, n := range nodes {
			index.ready(n.NodeID)
		}
	}
}

func TestSemanticPlanHashPreservesLayoutLinksAndArrayOrder(t *testing.T) {
	g := parallelDesignGraph()
	original := SemanticPlanHash(pgtype.UUID{}, g)
	g.Nodes[0].Position = Position{X: 980, Y: 25}
	g.Nodes[0].IssueID = "new-server-link"
	if g.Nodes[0].Assignee != nil {
		g.Nodes[0].Assignee.Name = "New display name"
	}
	g.Nodes[0], g.Nodes[len(g.Nodes)-1] = g.Nodes[len(g.Nodes)-1], g.Nodes[0]
	g.Edges[0].ID = "new-edge-id"
	if got := SemanticPlanHash(pgtype.UUID{}, g); got != original {
		t.Fatal("presentation or server links invalidated confirmation")
	}
	g.Nodes[0].Description += " substantive scope change"
	if got := SemanticPlanHash(pgtype.UUID{}, g); got == original {
		t.Fatal("scope change retained confirmation")
	}
}

func TestDependencyReadinessUsesActualEdgesAndInputRounds(t *testing.T) {
	g := Graph{Nodes: []Node{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}, Edges: []Edge{{Source: "a", Target: "b", Kind: "dependency"}, {Source: "a", Target: "c", Kind: "dependency"}, {Source: "b", Target: "d", Kind: "dependency"}, {Source: "c", Target: "a", Kind: "feedback"}}}
	nodes := []db.SeeyonWorkflowNode{{NodeID: "a", Round: 1, State: "accepted", InputRounds: []byte("{}")}, {NodeID: "b", Round: 1, State: "accepted", InputRounds: []byte(`{"a":1}`)}, {NodeID: "c", Round: 1, State: "running", InputRounds: []byte(`{"a":1}`)}, {NodeID: "d", Round: 1, State: "waiting", InputRounds: []byte("{}")}}
	if ready, why := DependencyReadiness(g, nodes, "d"); !ready {
		t.Fatalf("unrelated branch C blocked D: %s", why)
	}
	nodes[0].Round = 2
	if ready, _ := DependencyReadiness(g, nodes, "d"); ready {
		t.Fatal("old accepted B inputs were accepted after A changed round")
	}
	nodes[1].State = "blocked"
	if ready, _ := DependencyReadiness(g, nodes, "d"); ready {
		t.Fatal("blocked predecessor accepted")
	}
	if ready, _ := DependencyReadiness(g, nodes, "missing"); ready {
		t.Fatal("unknown node accepted")
	}
}

func TestChangedClosurePreservesUnaffectedParallelBranch(t *testing.T) {
	g := Graph{Nodes: []Node{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}, Edges: []Edge{{Source: "a", Target: "b", Kind: "dependency"}, {Source: "a", Target: "c", Kind: "dependency"}, {Source: "b", Target: "d", Kind: "dependency"}, {Source: "c", Target: "d", Kind: "dependency"}}}
	next := g
	next.Nodes = append([]Node{}, g.Nodes...)
	next.Nodes[1].Description = "updated B"
	affected := changedClosure(pgtype.UUID{}, g, next)
	if !affected["b"] || !affected["d"] || affected["a"] || affected["c"] {
		t.Fatalf("wrong affected closure: %v", affected)
	}
	next = g
	next.Edges = append([]Edge{}, g.Edges...)
	next.Edges = next.Edges[:len(next.Edges)-1]
	affected = changedClosure(pgtype.UUID{}, g, next)
	if !affected["d"] || affected["a"] || affected["b"] || affected["c"] {
		t.Fatalf("dependency edit invalidated unrelated work: %v", affected)
	}
}
