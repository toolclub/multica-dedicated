package workflows

import (
	"encoding/json"
	"fmt"
	"strings"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const reworkNotesStart = "\n<workflow_rework_notes>\n"
const reworkNotesEnd = "\n</workflow_rework_notes>"

type workflowReworkNote struct {
	Reasons           []string         `json:"reasons"`
	AffectedRounds    map[string]int32 `json:"affected_rounds"`
	DownstreamReasons []string         `json:"downstream_reasons,omitempty"`
}

func (note workflowReworkNote) reasonsFor(root, consumer string) []string {
	if root != consumer && len(note.DownstreamReasons) > 0 {
		return note.DownstreamReasons
	}
	return note.Reasons
}

func splitWorkflowReworkContext(text string) (string, map[string]workflowReworkNote) {
	notes := map[string]workflowReworkNote{}
	start := strings.LastIndex(text, reworkNotesStart)
	if start < 0 || !strings.HasSuffix(text, reworkNotesEnd) {
		return text, notes
	}
	raw := text[start+len(reworkNotesStart) : len(text)-len(reworkNotesEnd)]
	if err := json.Unmarshal([]byte(raw), &notes); err != nil || notes == nil {
		return text, map[string]workflowReworkNote{}
	}
	return text[:start], notes
}

// One replaceable block stores reasons once per requested root, with the exact
// affected rounds. Dispatch includes only notes applicable to that worker.
func mergeWorkflowReworkContext(base, previous string, g Graph, nodes []db.SeeyonWorkflowNode, reasons map[string][]string) string {
	base, _ = splitWorkflowReworkContext(base)
	_, notes := splitWorkflowReworkContext(previous)
	rounds := map[string]int32{}
	nodeOnly := map[string]bool{}
	for _, n := range nodes {
		if n.State != NodeRetired {
			rounds[n.NodeID] = n.Round
			nodeOnly[n.NodeID] = n.RetainedFromRound > 0
		}
	}
	for root, note := range notes {
		for id, round := range note.AffectedRounds {
			if rounds[id] != round {
				delete(note.AffectedRounds, id)
			}
		}
		if len(note.AffectedRounds) == 0 {
			delete(notes, root)
		} else {
			notes[root] = note
		}
	}
	for root, values := range reasons {
		current := workflowReworkNote{AffectedRounds: map[string]int32{}}
		for _, id := range reworkTargets(g, root, nodeOnly[root]) {
			if round, ok := rounds[id]; ok {
				current.AffectedRounds[id] = round
			}
		}
		if len(current.AffectedRounds) == 0 {
			continue
		}
		if old, ok := notes[root]; ok {
			if old.AffectedRounds[root] == rounds[root] {
				current.Reasons = append(current.Reasons, old.Reasons...)
			}
			// An earlier cascading rework may still be in progress below this
			// node. Preserve its original instructions on those exact rounds.
			if nodeOnly[root] {
				for id, round := range old.AffectedRounds {
					if id != root {
						current.AffectedRounds[id] = round
						current.DownstreamReasons = old.reasonsFor(root, id)
					}
				}
			}
		}
		seen := map[string]bool{}
		merged := append(current.Reasons, values...)
		current.Reasons = nil
		for _, reason := range merged {
			if reason = strings.TrimSpace(reason); reason != "" && !seen[reason] {
				current.Reasons = append(current.Reasons, reason)
				seen[reason] = true
			}
		}
		if len(current.Reasons) > 0 {
			notes[root] = current
		}
	}
	if len(notes) == 0 {
		return base
	}
	raw, _ := json.Marshal(notes)
	return base + reworkNotesStart + string(raw) + reworkNotesEnd
}

func dispatchWorkflowRequestContext(text, nodeID string, round int32) string {
	base, notes := splitWorkflowReworkContext(text)
	keys := map[string]bool{}
	for root, note := range notes {
		if note.AffectedRounds[nodeID] == round && round > 0 {
			keys[root] = true
		}
	}
	if len(keys) == 0 {
		return base
	}
	var output strings.Builder
	output.WriteString(base)
	output.WriteString("\n\nCurrent-round rework requests (retain the existing Issue and address these corrections):\n")
	for _, root := range sortedSet(keys) {
		note := notes[root]
		fmt.Fprintf(&output, "Requested node %s; your node %s, round %d:\n", root, nodeID, round)
		for _, reason := range note.reasonsFor(root, nodeID) {
			fmt.Fprintf(&output, "- %s\n", reason)
		}
	}
	return output.String()
}

// Project requirements without exposing the internal context envelope or old
// rounds; both the canvas and CLI read this same current-node projection.
func nodeReworkRequests(notes map[string]workflowReworkNote, nodeID string, round int32) []string {
	values := []string{}
	roots := map[string]bool{}
	for root, note := range notes {
		if round > 0 && note.AffectedRounds[nodeID] == round {
			roots[root] = true
		}
	}
	seen := map[string]bool{}
	for _, root := range sortedSet(roots) {
		for _, reason := range notes[root].reasonsFor(root, nodeID) {
			if !seen[reason] {
				values = append(values, reason)
				seen[reason] = true
			}
		}
	}
	return values
}
