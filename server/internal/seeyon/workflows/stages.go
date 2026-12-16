package workflows

// referenceStages groups the dependency DAG into advisory barrier stages.
// It annotates the model's reference text; it never writes or dispatches Issues.
func referenceStages(g Graph) map[string]int {
	if len(Validate(g, false)) != 0 {
		return nil
	}
	stages := make(map[string]int, len(g.Nodes))
	remaining := make(map[string]int, len(g.Nodes))
	next := make(map[string][]string, len(g.Nodes))
	for _, node := range g.Nodes {
		stages[node.ID] = 1
	}
	for _, edge := range g.Edges {
		if edge.Kind == "dependency" {
			next[edge.Source] = append(next[edge.Source], edge.Target)
			remaining[edge.Target]++
		}
	}
	queue := make([]string, 0, len(g.Nodes))
	for _, node := range g.Nodes {
		if remaining[node.ID] == 0 {
			queue = append(queue, node.ID)
		}
	}
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		for _, target := range next[id] {
			if stages[target] < stages[id]+1 {
				stages[target] = stages[id] + 1
			}
			remaining[target]--
			if remaining[target] == 0 {
				queue = append(queue, target)
			}
		}
	}
	return stages
}
