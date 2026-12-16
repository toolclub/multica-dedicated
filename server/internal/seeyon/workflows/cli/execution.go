package workflowcli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

// executionCommand sends intentions to the server; it never calculates readiness
// or edits Issue statuses locally. The server remains the authority for every gate.
func executionCommand(deps Dependencies) *cobra.Command {
	root := &cobra.Command{Use: "execution", Short: "Inspect and coordinate a confirmed workflow through server safeguards"}
	root.PersistentFlags().Bool("full", false, "Include all evidence and rework text in agent output")
	get := &cobra.Command{Use: "get <id>", Short: "Read current rounds, prerequisites and blockers", Args: cobra.ExactArgs(1)}
	get.Flags().String("node", "", "Return one node with its full evidence, rework and Issue facts")
	get.RunE = func(cmd *cobra.Command, args []string) error { return read(cmd, deps, args[0], "/execution") }
	root.AddCommand(get, frozenReceiptCommand(deps))
	for _, action := range []string{"confirm", "confirm-message", "reconcile", "pause", "resume", "rework", "accept", "takeover", "retry"} {
		cmd := &cobra.Command{Use: action + " <id>", Args: cobra.ExactArgs(1)}
		switch action {
		case "confirm", "confirm-message":
			cmd.Short = "Start the current applied plan"
			if action == "confirm" {
				cmd.Flags().Bool("authorize-execution", false, "Use your own authorization for future workflow dispatch")
			}
			if action == "confirm-message" {
				cmd.Short = "Confirm a plan using this chat task’s server-bound human message"
				cmd.Flags().String("message-id", "", "Current human message ID returned by execution get (optional)")
			}
			cmd.Flags().String("plan-hash", "", "Plan hash returned by execution get (required)")
		case "reconcile":
			cmd.Short = "Wake coordination; optionally retry abandoned operations"
			cmd.Flags().StringArray("confirmed-stop", nil, "Attest an execution is physically stopped: task-UUID@RFC3339-dispatched-at (repeatable; never infer from timeout)")
			cmd.Flags().Int64("version", 0, "Observed execution version for an explicit retry of abandoned operations (optional)")
		default:
			cmd.Short = "Request " + action + " with execution version checks"
			cmd.Flags().Int64("version", 0, "Execution version returned by execution get (required)")
		}
		if action == "rework" || action == "accept" || action == "takeover" || action == "retry" {
			cmd.Flags().String("node", "", "Stable node ID (required)")
		}
		if action == "rework" {
			cmd.Flags().Bool("node-only", false, "Redo only this node and keep work already started or accepted downstream")
			cmd.Flags().Bool("amendment", false, "Only supplement the observed round, never restart it. Use with --round, --dispatch-epoch and --issue-revision")
			cmd.Flags().String("reason", "", "Reason and affected scope (required)")
			cmd.Flags().Int32("round", 0, "Observed node round")
			cmd.Flags().Int64("dispatch-epoch", 0, "Observed node dispatch epoch")
			cmd.Flags().Int64("issue-revision", 0, "Observed delivery revision; reuse these observations when retrying")
			cmd.MarkFlagsRequiredTogether("round", "dispatch-epoch", "issue-revision")
		}
		if action == "accept" {
			cmd.Flags().Int32("round", 0, "Current node round (required)")
			cmd.Flags().String("evidence", "", "Optional acceptance evidence JSON (note, attachments with id, merge_requests with url and optional head_sha)")
			cmd.Flags().Int64("issue-revision", 0, "Observed Issue revision (required)")
		}
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			if err := validID(args[0]); err != nil {
				return err
			}
			body := map[string]any{}
			if action == "confirm" || action == "confirm-message" {
				hash, _ := cmd.Flags().GetString("plan-hash")
				if strings.TrimSpace(hash) == "" {
					return fmt.Errorf("--plan-hash is required; inspect execution get first")
				}
				body["plan_hash"] = hash
				if action == "confirm" {
					authorize, _ := cmd.Flags().GetBool("authorize-execution")
					if authorize {
						body["authorize_execution"] = true
					}
				}
				if action == "confirm-message" {
					message, _ := cmd.Flags().GetString("message-id")
					if message != "" {
						if err := validID(message); err != nil {
							return err
						}
						body["message_id"] = message
					}
				}
			} else if action != "reconcile" || cmd.Flags().Changed("version") {
				version, _ := cmd.Flags().GetInt64("version")
				if version < 1 {
					return fmt.Errorf("--version must be the positive execution version returned by execution get")
				}
				body["version"] = version
			}
			if action == "rework" || action == "accept" || action == "takeover" || action == "retry" {
				node, _ := cmd.Flags().GetString("node")
				if strings.TrimSpace(node) == "" {
					return fmt.Errorf("--node is required")
				}
				body["node_id"] = node
			}
			if action == "rework" {
				reason, _ := cmd.Flags().GetString("reason")
				if strings.TrimSpace(reason) == "" {
					return fmt.Errorf("--reason is required")
				}
				body["reason"] = reason
				if only, _ := cmd.Flags().GetBool("node-only"); only {
					body["node_only"] = true
				}
				if amend, _ := cmd.Flags().GetBool("amendment"); amend {
					if !cmd.Flags().Changed("round") {
						return fmt.Errorf("--amendment needs --round, --dispatch-epoch and --issue-revision from the observed execution")
					}
					body["amendment"] = true
				}
				if cmd.Flags().Changed("round") {
					round, _ := cmd.Flags().GetInt32("round")
					epoch, _ := cmd.Flags().GetInt64("dispatch-epoch")
					revision, _ := cmd.Flags().GetInt64("issue-revision")
					if round < 1 || epoch < 1 || revision < 1 {
						return fmt.Errorf("observed round, dispatch epoch and issue revision must be positive")
					}
					body["round"], body["dispatch_epoch"], body["issue_revision"] = round, epoch, revision
				}
			}
			if action == "accept" {
				round, _ := cmd.Flags().GetInt32("round")
				revision, _ := cmd.Flags().GetInt64("issue-revision")
				if round < 1 || revision < 1 {
					return fmt.Errorf("--round and --issue-revision must be positive")
				}
				body["round"], body["issue_revision"] = round, revision
				if raw, _ := cmd.Flags().GetString("evidence"); raw != "" {
					var evidence map[string]any
					if err := json.Unmarshal([]byte(raw), &evidence); err != nil || evidence == nil {
						return fmt.Errorf("--evidence must be a JSON object")
					}
					body["acceptance_evidence"] = evidence
				}
			}
			if action == "reconcile" {
				values, _ := cmd.Flags().GetStringArray("confirmed-stop")
				if cmd.Flags().Changed("confirmed-stop") && len(values) == 0 {
					return fmt.Errorf("--confirmed-stop must use task-UUID@RFC3339-dispatched-at from execution get")
				}
				if len(values) > 0 {
					stops := make([]map[string]string, 0, len(values))
					for _, value := range values {
						id, stamp, ok := strings.Cut(value, "@")
						if !ok || validID(strings.TrimSpace(id)) != nil {
							return fmt.Errorf("--confirmed-stop must use task-UUID@RFC3339-dispatched-at from execution get")
						}
						dispatch, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(stamp))
						if err != nil {
							return fmt.Errorf("--confirmed-stop requires the RFC3339 dispatch timestamp returned by execution get")
						}
						stops = append(stops, map[string]string{"task_id": strings.TrimSpace(id), "dispatched_at": dispatch.UTC().Format(time.RFC3339Nano)})
					}
					body["confirmed_stops"] = stops
				}
			}
			client, err := deps.NewClient(cmd)
			if err != nil {
				return err
			}
			ctx, cancel := cli.APIContext(cmd.Context())
			defer cancel()
			if body["acceptance_evidence"] != nil || body["node_only"] == true {
				var config struct {
					Supports bool `json:"supports_status_intent"`
					NodeOnly bool `json:"supports_node_only_rework"`
				}
				if err := client.GetJSON(ctx, "/api/seeyon/workflows/config", &config); err != nil {
					return err
				}
				if body["node_only"] == true && !config.NodeOnly {
					return fmt.Errorf("this server cannot rework a single node without restarting downstream work")
				}
				if body["acceptance_evidence"] != nil && !config.Supports {
					return fmt.Errorf("this server cannot record explicit workflow acceptance evidence")
				}
			}
			var result json.RawMessage
			if err := client.PostJSON(ctx, apiBase+"/"+args[0]+"/execution/"+action, body, &result); err != nil {
				return err
			}
			return printExecution(cmd, client, result)
		}
		root.AddCommand(cmd)
	}
	return root
}
