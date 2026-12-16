package workflows

import (
	"reflect"
	"strings"
	"testing"
)

func parallelDesignGraph() Graph {
	// Deliberately put the join first and reverse the edge order. Neither
	// array order nor canvas positions may serialize parallel work.
	node := func(id string) Node {
		return Node{ID: id, Title: id, Description: "Deliver the work", Assignee: &Assignee{Type: "member", ID: "00000000-0000-0000-0000-000000000001"}}
	}
	return Graph{
		Nodes: []Node{node("accept"), node("test-design"), node("confirm"), node("dev-design")},
		Edges: []Edge{
			{ID: "join-test", Source: "test-design", Target: "accept", Kind: "dependency"},
			{ID: "join-dev", Source: "dev-design", Target: "accept", Kind: "dependency"},
			{ID: "start-test", Source: "confirm", Target: "test-design", Kind: "dependency"},
			{ID: "start-dev", Source: "confirm", Target: "dev-design", Kind: "dependency"},
		},
	}
}

func TestReferenceStagesPreserveParallelBranchesAndJoin(t *testing.T) {
	g := parallelDesignGraph()
	g.Nodes[0].Assignee = &Assignee{Type: "squad", ID: "00000000-0000-0000-0000-000000000002"}
	g.Nodes[1].Assignee.ID = "00000000-0000-0000-0000-000000000003"
	g.Nodes[3].Assignee.Type = "agent"
	original := Render("plan", "Design", 1, g)
	want := map[string]int{"confirm": 1, "dev-design": 2, "test-design": 2, "accept": 3}
	if got := referenceStages(g); !reflect.DeepEqual(got, want) {
		t.Fatalf("parallel work was serialized or join released early: %v", got)
	}
	for id, stage := range map[string]string{"confirm": "1", "dev-design": "2", "test-design": "2", "accept": "3"} {
		section := strings.SplitN(strings.SplitN(original, "节点 "+id+"：", 2)[1], "\n节点 ", 2)[0]
		if !strings.Contains(section, "建议阶段（Issue --stage）："+stage+"\n") {
			t.Fatalf("Mika text lost the stage for %s: %q", id, section)
		}
	}
	g.Edges = append(g.Edges, Edge{ID: "rework", Source: "accept", Target: "dev-design", Kind: "feedback", Label: "Design rejected"})
	if got := referenceStages(g); !reflect.DeepEqual(got, want) {
		t.Fatalf("feedback changed initial stage groups: %v", got)
	}
}

func TestReferenceStagesWaitForLongestDependencyPath(t *testing.T) {
	g := parallelDesignGraph()
	g.Edges = append(g.Edges, Edge{ID: "serial-design", Source: "dev-design", Target: "test-design", Kind: "dependency"})
	if got := referenceStages(g); got["dev-design"] != 2 || got["test-design"] != 3 || got["accept"] != 4 {
		t.Fatalf("explicit serial dependency was ignored: %v", got)
	}
	g.Edges = append(g.Edges, Edge{ID: "cycle", Source: "accept", Target: "confirm", Kind: "dependency"})
	if got := referenceStages(g); got != nil {
		t.Fatalf("invalid graph received misleading stage advice: %v", got)
	}
}
