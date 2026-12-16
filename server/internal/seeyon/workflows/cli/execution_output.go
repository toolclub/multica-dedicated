package workflowcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

// Keep the public JSON and frozen handoff intact. In a task, avoid reprinting
// every upstream review and correction on each execution read or mutation.
func printExecution(cmd *cobra.Command, client *cli.APIClient, raw json.RawMessage) error {
	full, _ := cmd.Flags().GetBool("full")
	nodeID := ""
	if cmd.Name() == "get" {
		nodeID, _ = cmd.Flags().GetString("node")
	}
	if nodeID == "" && (full || !strings.HasPrefix(client.Token, cli.TaskTokenPrefix)) {
		return cli.PrintJSON(cmd.OutOrStdout(), raw)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var state map[string]any
	if err := decoder.Decode(&state); err != nil {
		return err
	}
	nodes, _ := state["nodes"].([]any)
	if nodeID != "" {
		for _, item := range nodes {
			node, _ := item.(map[string]any)
			if node["node_id"] != nodeID {
				continue
			}
			state["nodes"] = []any{node}
			facts, _ := state["issue_facts"].([]any)
			selected := []any{}
			issueID, _ := node["issue_id"].(string)
			for _, value := range facts {
				fact, _ := value.(map[string]any)
				if issueID != "" && fact["id"] == issueID {
					selected = append(selected, value)
				}
			}
			state["issue_facts"] = selected
			return cli.PrintJSON(cmd.OutOrStdout(), state)
		}
		return fmt.Errorf("node %q not in this execution", nodeID)
	}
	omitted := false
	for _, item := range nodes {
		node, _ := item.(map[string]any)
		if evidence, _ := node["acceptance_evidence"].(map[string]any); evidence != nil {
			if note, _ := evidence["note"].(string); len(note) > 128 {
				omitted = true
				delete(evidence, "note")
				node["acceptance_note_omitted"] = true
			}
		}
		for _, key := range []string{"rework_requests", "pending_rework_requests", "rework_deliveries"} {
			list, _ := node[key].([]any)
			if len(list) == 0 {
				continue
			}
			body, _ := json.Marshal(list)
			if len(body) <= 256 {
				continue
			}
			omitted = true
			node[key+"_count"] = len(list)
			delete(node, key)
			if key == "rework_deliveries" {
				last, _ := list[len(list)-1].(map[string]any)
				node["last_delivery_status"] = last["status"]
			}
		}
	}
	if omitted {
		state["detail"] = "For omitted notes or rework text, read workflow execution get <id> --node <node_id> before relying on it. Use --full for all nodes."
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(state)
}
