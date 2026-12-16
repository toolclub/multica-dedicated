package workflows

import (
	"fmt"
	"strings"
	"testing"
)

func validGraph() Graph {
	return Graph{Nodes: []Node{{ID: "design", Title: "设计", Description: "明确验收要求", Assignee: &Assignee{Type: "member", ID: "00000000-0000-0000-0000-000000000001"}}, {ID: "test", Title: "接口测试", Description: "验证接口", Assignee: &Assignee{Type: "member", ID: "00000000-0000-0000-0000-000000000001"}}}, Edges: []Edge{{ID: "e1", Source: "design", Target: "test", Kind: "dependency"}}}
}
func TestDraftAndAppliedValidation(t *testing.T) {
	g := EmptyGraph()
	if len(Validate(g, false)) != 0 || len(Validate(g, true)) == 0 {
		t.Fatal("draft and applied gates collapsed")
	}
	g = validGraph()
	if p := Validate(g, true); len(p) != 0 {
		t.Fatal(p)
	}
	g.Nodes[0].Description = ""
	if p := Validate(g, true); len(p) != 1 || p[0].Field != "description" {
		t.Fatal(p)
	}
}

func TestTemplateValidationAllowsUnassignedRolesButStillRequiresContent(t *testing.T) {
	g := validGraph()
	for i := range g.Nodes {
		g.Nodes[i].Assignee = nil
	}
	if p := validateGraph(g, true, false); len(p) != 0 {
		t.Fatalf("template must allow unassigned roles: %v", p)
	}
	if p := Validate(g, true); len(p) != len(g.Nodes) {
		t.Fatalf("an applied reference still requires every assignee: %v", p)
	}
	g.Nodes[0].Description = ""
	if p := validateGraph(g, true, false); len(p) != 1 || p[0].Field != "description" {
		t.Fatalf("template content requirements were relaxed: %v", p)
	}
	g.Nodes[0].Description = "明确验收要求"
	g.Edges = append(g.Edges, Edge{ID: "feedback", Source: "test", Target: "design", Kind: "feedback"})
	if p := validateGraph(g, true, false); len(p) != 1 || p[0].Field != "edges" {
		t.Fatalf("template must require a rework condition: %v", p)
	}
}
func TestDependencyCycleRequiresExplicitFeedback(t *testing.T) {
	g := validGraph()
	g.Edges = append(g.Edges, Edge{ID: "return", Source: "test", Target: "design", Kind: "dependency"})
	if len(Validate(g, true)) == 0 {
		t.Fatal("accepted cycle")
	}
	g.Edges[1].Kind = "feedback"
	if len(Validate(g, true)) == 0 {
		t.Fatal("accepted unlabeled feedback")
	}
	g.Edges[1].Label = "验收失败"
	if p := Validate(g, true); len(p) > 0 {
		t.Fatal(p)
	}
}
func TestTextContainsAllModelRelevantFields(t *testing.T) {
	g := validGraph()
	g.Nodes[0].Deliverable = "设计文档"
	g.Nodes[0].Acceptance = "人工确认"
	g.Nodes[0].RequiresConfirmation = true
	g.Nodes[0].IssueID = "issue-uuid"
	text := Render("reference-id", "登录研发", 3, g)
	if strings.Count(text, "本轮交付通过验收后继续") != 1 || strings.Contains(text, "委托 Mika") {
		t.Error("a review gate must describe the required outcome without suggesting a delegation")
	}
	for _, part := range []string{"reference-id", "登录研发", "revision=\"3\"", "明确验收要求", "设计文档", "人工确认", "issue-uuid", "design -> test", "不表示执行授权"} {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q", part)
		}
	}
}

func TestLayoutOnlyNormalizesOverlappingAgentNodes(t *testing.T) {
	g := validGraph()
	g.Nodes[0].Position = Position{X: 100, Y: 200}
	g.Nodes[1].Position = Position{X: 150, Y: 230}
	laidOut := LayoutIfOverlapping(g)
	if laidOut.Nodes[0].Position != (Position{X: 0, Y: 0}) || laidOut.Nodes[1].Position != (Position{X: 300, Y: 0}) {
		t.Fatalf("overlapping nodes remain unreadable: %+v", laidOut.Nodes)
	}
	g.Nodes[1].Position = Position{X: 500, Y: 230}
	unchanged := LayoutIfOverlapping(g)
	if unchanged.Nodes[0].Position != g.Nodes[0].Position || unchanged.Nodes[1].Position != g.Nodes[1].Position {
		t.Fatal("non-overlapping user layout was changed")
	}
}

func TestReferenceRejectsExcessiveContextWithoutSilentlyDroppingNodes(t *testing.T) {
	g := validGraph()
	for i := 0; i < 5; i++ {
		n := g.Nodes[0]
		n.ID = fmt.Sprint("large-", i)
		n.Description = strings.Repeat("x", 18000)
		g.Nodes = append(g.Nodes, n)
	}
	found := false
	for _, p := range Validate(g, true) {
		if p.Field == "context" {
			found = true
		}
	}
	if !found {
		t.Fatal("oversized reference accepted")
	}
	for _, p := range Validate(g, false) {
		if p.Field == "context" {
			t.Fatal("incomplete draft cannot be saved")
		}
	}
}

func TestMermaidUsesSafeIDsAndRetainsFeedback(t *testing.T) {
	g := validGraph()
	g.Nodes[0].ID = "bad]\nclick anything"
	g.Nodes[0].Title = "Design \"quoted\" <input>"
	g.Edges[0].Source = g.Nodes[0].ID
	g.Edges = append(g.Edges, Edge{ID: "return", Source: g.Nodes[1].ID, Target: g.Nodes[0].ID, Kind: "feedback", Label: "Failed \"review\""})
	diagram := RenderMermaid(g)
	if !strings.HasPrefix(diagram, "flowchart LR\n") || strings.Contains(diagram, "click anything") || strings.Contains(diagram, "title=") {
		t.Fatalf("unsafe Mermaid: %s", diagram)
	}
	if !strings.Contains(diagram, "n0 --> n1") || !strings.Contains(diagram, "n1 -.->") || !strings.Contains(diagram, "&#34;") {
		t.Fatalf("lost graph semantics: %s", diagram)
	}
}
