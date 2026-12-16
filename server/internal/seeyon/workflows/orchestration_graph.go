package workflows

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// SemanticPlanHash excludes presentation and links written by the server.
// Changing a name, position or automatic Issue association cannot revoke consent.
func SemanticPlanHash(projectID pgtype.UUID, g Graph) string {
	canonical := g
	canonical.Nodes = append([]Node{}, g.Nodes...)
	canonical.Edges = append([]Edge{}, g.Edges...)
	for i := range canonical.Nodes {
		n := &canonical.Nodes[i]
		n.Position = Position{}
		n.IssueID = ""
		if n.Assignee != nil {
			a := *n.Assignee
			a.Name = ""
			n.Assignee = &a
		}
	}
	for i := range canonical.Edges {
		canonical.Edges[i].ID = ""
	}
	sort.Slice(canonical.Nodes, func(i, j int) bool { return canonical.Nodes[i].ID < canonical.Nodes[j].ID })
	sort.Slice(canonical.Edges, func(i, j int) bool {
		a, _ := json.Marshal(canonical.Edges[i])
		b, _ := json.Marshal(canonical.Edges[j])
		return string(a) < string(b)
	})
	raw, _ := json.Marshal(struct {
		Project string
		Graph   Graph
	}{str(projectID), canonical})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// DependencyReadiness uses real edges, never the advisory stage number.
func DependencyReadiness(g Graph, nodes []db.SeeyonWorkflowNode, nodeID string) (bool, string) {
	return indexDependencies(g, nodes).ready(nodeID)
}

type dependencyIndex struct {
	consumed     map[string]int32
	known        map[string]bool
	nodes        map[string]*db.SeeyonWorkflowNode
	predecessors map[string][]string
}

func indexDependencies(g Graph, nodes []db.SeeyonWorkflowNode) *dependencyIndex {
	index := &dependencyIndex{known: make(map[string]bool, len(g.Nodes)), nodes: make(map[string]*db.SeeyonWorkflowNode, len(nodes)), predecessors: make(map[string][]string, len(g.Nodes))}
	for _, n := range g.Nodes {
		index.known[n.ID] = true
	}
	for i := range nodes {
		index.nodes[nodes[i].NodeID] = &nodes[i]
	}
	for _, edge := range g.Edges {
		if edge.Kind == "dependency" {
			index.predecessors[edge.Target] = append(index.predecessors[edge.Target], edge.Source)
		}
	}
	// A native reopen leaves started consumers on their original deliveries.
	// Recover that boundary from the actual direct edges, including workflows
	// already running when retained_from_round was introduced.
	for id, parents := range index.predecessors {
		consumer := index.nodes[id]
		if consumer == nil || consumer.State == NodeWaiting || consumer.State == NodeReady || consumer.State == NodeRetired {
			continue
		}
		var rounds map[string]int32
		for _, parent := range parents {
			source := index.nodes[parent]
			if source == nil || source.Round < 2 {
				continue
			}
			if rounds == nil && json.Unmarshal(consumer.InputRounds, &rounds) != nil {
				break
			}
			round := rounds[parent]
			if round > 0 && round < source.Round && (index.consumed[parent] == 0 || round < index.consumed[parent]) {
				if index.consumed == nil {
					index.consumed = make(map[string]int32)
				}
				index.consumed[parent] = round
			}
		}
	}
	return index
}

// A native reopen keeps consumers intact, but unlike node-only rework it
// still needs a new acceptance before the old inputs can release a join.
func (index *dependencyIndex) retainedFrom(source *db.SeeyonWorkflowNode) int32 {
	first := source.RetainedFromRound
	if first == 0 && (source.State != NodeAccepted || !hasAcceptedResult(*source)) {
		return 0
	}
	if used := index.consumed[source.NodeID]; used > 0 && (first == 0 || used < first) {
		return used
	}
	return first
}

func retainedInput(round, first, current int32) bool {
	return first > 0 && round >= first && round < current
}

func (index *dependencyIndex) consumedRetainedInput(nodeID, source string) bool {
	upstream, consumer := index.nodes[source], index.nodes[nodeID]
	if upstream == nil || consumer == nil || consumer.State == NodeWaiting || consumer.State == NodeReady {
		return false
	}
	first := index.retainedFrom(upstream)
	if first == 0 {
		return false
	}
	var inputs map[string]int32
	return json.Unmarshal(consumer.InputRounds, &inputs) == nil && retainedInput(inputs[source], first, upstream.Round)
}

func (index *dependencyIndex) ready(nodeID string) (bool, string) {
	if !index.known[nodeID] {
		return false, "workflow_node_not_found"
	}
	for _, source := range index.predecessors[nodeID] {
		if index.consumedRetainedInput(nodeID, source) {
			continue
		}
		predecessor, ok := index.nodes[source]
		if !ok || predecessor.State != "accepted" {
			return false, "workflow_waiting_for_predecessor"
		}
		if manuallyCompleted(*predecessor) {
			continue
		}
		var inputs map[string]int32
		if json.Unmarshal(predecessor.InputRounds, &inputs) != nil {
			return false, "workflow_inputs_stale"
		}
		for id, round := range inputs {
			current := index.nodes[id]
			if current != nil && (current.Round == round && current.State == NodeAccepted || retainedInput(round, index.retainedFrom(current), current.Round)) {
				continue
			}
			return false, "workflow_inputs_stale"
		}
	}
	return true, ""
}

// An explicit completion supplies the node's result even if its own inputs
// were bypassed. A dependency through another branch still applies.
func (index *dependencyIndex) requiredPredecessors(nodeID string) map[string]bool {
	seen := make(map[string]bool)
	var visit func(string)
	visit = func(id string) {
		for _, source := range index.predecessors[id] {
			if seen[source] || index.consumedRetainedInput(id, source) {
				continue
			}
			seen[source] = true
			if n := index.nodes[source]; n == nil || !manuallyCompleted(*n) {
				visit(source)
			}
		}
	}
	visit(nodeID)
	return seen
}

func inputRounds(g Graph, nodes []db.SeeyonWorkflowNode, id string) map[string]int32 {
	result := map[string]int32{}
	for _, edge := range g.Edges {
		if edge.Kind == "dependency" && edge.Target == id {
			for _, n := range nodes {
				if n.NodeID == edge.Source {
					result[n.NodeID] = n.Round
				}
			}
		}
	}
	return result
}

// AffectedNodes returns a deterministic dependency closure. Feedback represents
// a requested rework condition and must not silently become an execution loop.
func AffectedNodes(g Graph, nodeID string) []string {
	seen := map[string]bool{}
	for _, n := range g.Nodes {
		if n.ID == nodeID {
			seen[nodeID] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, e := range g.Edges {
			if e.Kind == "dependency" && seen[e.Source] && !seen[e.Target] {
				seen[e.Target] = true
				changed = true
			}
		}
	}
	result := make([]string, 0, len(seen))
	for id := range seen {
		result = append(result, id)
	}
	sort.Strings(result)
	return result
}
