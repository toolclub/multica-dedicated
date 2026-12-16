// Package workflows owns Seeyon's editable reference plans. It never executes nodes.
package workflows

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
)

type Assignee struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
type Node struct {
	ID                   string    `json:"id"`
	Title                string    `json:"title"`
	Description          string    `json:"description"`
	Assignee             *Assignee `json:"assignee"`
	Position             Position  `json:"position"`
	IssueID              string    `json:"issue_id,omitempty"`
	Deliverable          string    `json:"deliverable,omitempty"`
	Acceptance           string    `json:"acceptance,omitempty"`
	RequiresConfirmation bool      `json:"requires_confirmation,omitempty"`
}
type Edge struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"`
	Label  string `json:"label,omitempty"`
}
type Graph struct {
	Nodes       []Node `json:"nodes"`
	Edges       []Edge `json:"edges"`
	Description string `json:"description,omitempty"`
}
type Problem struct {
	Code    string `json:"code,omitempty"`
	NodeID  string `json:"node_id,omitempty"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

func EmptyGraph() Graph { return Graph{Nodes: []Node{}, Edges: []Edge{}} }

// LayoutIfOverlapping keeps a manually arranged graph intact. When an agent
// inserts a node on top of an existing one, derive readable DAG positions
// before publishing so every client receives the same legible reference.
func LayoutIfOverlapping(g Graph) Graph {
	const minX, minY = 224.0, 220.0
	overlaps := false
	for i := 0; i < len(g.Nodes) && !overlaps; i++ {
		for j := i + 1; j < len(g.Nodes); j++ {
			if math.Abs(g.Nodes[i].Position.X-g.Nodes[j].Position.X) < minX &&
				math.Abs(g.Nodes[i].Position.Y-g.Nodes[j].Position.Y) < minY {
				overlaps = true
				break
			}
		}
	}
	if !overlaps {
		return g
	}
	depths := make(map[string]int, len(g.Nodes))
	for range g.Nodes {
		for _, edge := range g.Edges {
			if edge.Kind == "dependency" && depths[edge.Target] < depths[edge.Source]+1 {
				depths[edge.Target] = depths[edge.Source] + 1
			}
		}
	}
	rows := map[int]int{}
	nodes := make([]Node, len(g.Nodes))
	copy(nodes, g.Nodes)
	for i := range nodes {
		depth := depths[nodes[i].ID]
		row := rows[depth]
		rows[depth]++
		nodes[i].Position = Position{X: float64(depth * 300), Y: float64(row * 260)}
	}
	g.Nodes = nodes
	return g
}
func DecodeGraph(raw []byte) (Graph, error) {
	var g Graph
	err := json.Unmarshal(raw, &g)
	if g.Nodes == nil {
		g.Nodes = []Node{}
	}
	if g.Edges == nil {
		g.Edges = []Edge{}
	}
	return g, err
}

// Validate checks shape even for drafts, and required content when applying.
func Validate(g Graph, complete bool) []Problem {
	return validateGraph(g, complete, true)
}

func validateGraph(g Graph, complete, requireAssignee bool) []Problem {
	p := []Problem{}
	add := func(id, field, code, msg string) {
		p = append(p, Problem{NodeID: id, Field: field, Code: code, Message: msg})
	}
	if len([]rune(g.Description)) > 4000 {
		add("", "workflow_description", "workflow_description_limit", "工作流补充说明最多 4000 字")
	}
	if len(g.Nodes) > 200 || len(g.Edges) > 500 {
		add("", "graph", "graph_limit", "最多支持 200 个节点和 500 条连线")
	}
	if complete && len(g.Nodes) == 0 {
		add("", "nodes", "nodes_required", "请至少添加一个工作节点")
	}
	ids := map[string]bool{}
	adj := map[string][]string{}
	for _, n := range g.Nodes {
		if strings.TrimSpace(n.ID) == "" || ids[n.ID] {
			add(n.ID, "id", "node_id_invalid", "节点标识为空或重复")
		}
		ids[n.ID] = true
		if math.IsNaN(n.Position.X) || math.IsInf(n.Position.X, 0) || math.IsNaN(n.Position.Y) || math.IsInf(n.Position.Y, 0) {
			add(n.ID, "position", "position_invalid", "节点位置无效")
		}
		if len(n.Title) > 500 || len(n.Description) > 20000 {
			add(n.ID, "description", "node_content_limit", "节点内容过长")
		}
		if complete {
			if strings.TrimSpace(n.Title) == "" {
				add(n.ID, "title", "title_required", "请填写节点标题")
			}
			if strings.TrimSpace(n.Description) == "" {
				add(n.ID, "description", "description_required", "请填写节点描述")
			}
			if (requireAssignee || n.Assignee != nil) && (n.Assignee == nil || n.Assignee.ID == "") {
				add(n.ID, "assignee", "assignee_required", "请选择负责人")
			}
		}
	}
	edges := map[string]bool{}
	for _, e := range g.Edges {
		if e.ID == "" || edges[e.ID] {
			add("", "edges", "edge_id_invalid", "连线标识为空或重复")
		}
		edges[e.ID] = true
		if !ids[e.Source] || !ids[e.Target] || e.Source == e.Target {
			add(e.Target, "edges", "edge_endpoint_invalid", "连线端点无效")
		}
		if e.Kind != "dependency" && e.Kind != "feedback" {
			add(e.Target, "edges", "edge_kind_invalid", "连线类型无效")
		}
		if e.Kind == "dependency" {
			adj[e.Source] = append(adj[e.Source], e.Target)
		}
		if complete && e.Kind == "feedback" && strings.TrimSpace(e.Label) == "" {
			add(e.Target, "edges", "feedback_label_required", "请填写返工条件")
		}
	}
	state := map[string]int{}
	var visit func(string) bool
	visit = func(id string) bool {
		if state[id] == 1 {
			return true
		}
		if state[id] == 2 {
			return false
		}
		state[id] = 1
		for _, next := range adj[id] {
			if visit(next) {
				return true
			}
		}
		state[id] = 2
		return false
	}
	for _, node := range g.Nodes {
		if visit(node.ID) {
			add(node.ID, "edges", "dependency_cycle", "前置依赖存在循环，请把返工关系改为返工线")
			break
		}
	}
	if complete && len(Render("", "", 0, g)) > 64*1024 {
		add("", "context", "context_limit", "工作流参考文字超过 64 KiB，请缩短节点内容或拆成较小的流程")
	}
	return p
}

// Render uses stable node IDs and sorted edges so a text-only model gets the complete plan.
func Render(id, name string, revision int32, g Graph) string {
	var b strings.Builder
	stages := referenceStages(g)
	fmt.Fprintf(&b, "\n<workflow_reference id=%q revision=%q>\n参考流程：%s\n这是编排参考文档；保存或修改不表示执行授权。以用户对话确认的要求为准。\n", id, fmt.Sprint(revision), name)
	if strings.TrimSpace(g.Description) != "" {
		fmt.Fprintf(&b, "工作流补充说明（用户填写）：\n%s\n", g.Description)
	}
	for _, n := range g.Nodes {
		fmt.Fprintf(&b, "\n节点 %s：%s\n描述：%s\n", n.ID, n.Title, n.Description)
		if stage, ok := stages[n.ID]; ok {
			fmt.Fprintf(&b, "建议阶段（Issue --stage）：%d\n", stage)
		}
		if n.Assignee != nil {
			fmt.Fprintf(&b, "负责人：%s / %s / %s\n", n.Assignee.Type, n.Assignee.Name, n.Assignee.ID)
		}
		if n.IssueID != "" {
			fmt.Fprintf(&b, "关联 Issue：%s\n", n.IssueID)
		}
		if n.Deliverable != "" {
			fmt.Fprintf(&b, "交付：%s\n", n.Deliverable)
		}
		if n.Acceptance != "" {
			fmt.Fprintf(&b, "完成标准：%s\n", n.Acceptance)
		}
		if n.RequiresConfirmation {
			b.WriteString("本轮交付通过验收后继续。\n")
		}
	}
	edges := append([]Edge{}, g.Edges...)
	sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })
	b.WriteString("\n关系：\n")
	for _, e := range edges {
		fmt.Fprintf(&b, "%s -> %s [%s] %s\n", e.Source, e.Target, e.Kind, e.Label)
	}
	if len(stages) > 0 {
		b.WriteString("\n阶段分组建议：按前置依赖分层，同层节点共用阶段号，可并行安排；阶段号不是节点序号或画布位置。汇合节点须检查全部前置任务完成；返工线不参与首次阶段分组。这是使用现有 Issue 阶段屏障的参考，复杂分支还须逐项核对真实依赖、验收结果和任务状态。\n")
	}
	b.WriteString("\n参考流程图（标题放在图外，直接使用此 Mermaid）：\n```mermaid\n")
	b.WriteString(RenderMermaid(g))
	b.WriteString("```\n</workflow_reference>\n")
	return b.String()
}

// RenderMermaid uses generated identifiers and escaped labels; models do not
// need to reconstruct syntax, and arbitrary node IDs never become directives.
func RenderMermaid(g Graph) string {
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	ids := map[string]string{}
	label := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(html.EscapeString(s), "`", "&#96;"), "\n", " ")
	}
	for i, n := range g.Nodes {
		id := fmt.Sprintf("n%d", i)
		ids[n.ID] = id
		title := label(n.Title)
		if n.Assignee != nil && n.Assignee.Name != "" {
			title += "<br/>" + label(n.Assignee.Name)
		}
		fmt.Fprintf(&b, "  %s[\"%s\"]\n", id, title)
	}
	for _, e := range g.Edges {
		from, f := ids[e.Source]
		to, t := ids[e.Target]
		if !f || !t {
			continue
		}
		arrow := "-->"
		if e.Kind == "feedback" {
			arrow = "-.->"
		}
		if e.Label != "" {
			fmt.Fprintf(&b, "  %s %s|\"%s\"| %s\n", from, arrow, label(e.Label), to)
		} else {
			fmt.Fprintf(&b, "  %s %s %s\n", from, arrow, to)
		}
	}
	return b.String()
}
