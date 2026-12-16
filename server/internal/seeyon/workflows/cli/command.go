// Package workflowcli exposes reference documents and server-validated coordination.
package workflowcli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

const apiBase = "/api/seeyon/workflows/references"
const templateAPI = "/api/seeyon/workflows/templates"
const maxGraphBytes = 1 << 20

type Dependencies struct {
	NewClient    func(*cobra.Command) (*cli.APIClient, error)
	ResolveIssue func(context.Context, *cli.APIClient, string) (string, error)
}

// NewCommand keeps the community CLI entry point to a registration hook.
func NewCommand(deps Dependencies) *cobra.Command {
	root := &cobra.Command{
		Use: "workflow", Short: "Create workflows and coordinate confirmed plans",
		Long: "Create a workflow, or read and edit an existing reference. Drafts stay editable. Applying a revision updates a started workflow automatically.\nThe execution subcommands coordinate confirmed plans through server safeguards.\nRead the document first; supply its version when writing. If the version is stale,\nread again and reconcile your changes. Task credentials can\nonly access references associated with their authorized conversation or issue.",
	}
	root.PersistentFlags().String("output", "json", "Output format: json")
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		format, _ := cmd.Flags().GetString("output")
		if format != "json" {
			return fmt.Errorf("unsupported output format %q; workflow commands return json", format)
		}
		return nil
	}
	get := &cobra.Command{Use: "get <id>", Short: "Read the draft and current applied reference", Args: cobra.ExactArgs(1)}
	get.Flags().Bool("template", false, "Read a reusable template")
	get.RunE = func(cmd *cobra.Command, args []string) error { return read(cmd, deps, args[0], "") }
	history := &cobra.Command{Use: "revisions <id>", Short: "Read immutable applied versions", Args: cobra.ExactArgs(1)}
	history.RunE = func(cmd *cobra.Command, args []string) error { return read(cmd, deps, args[0], "/revisions") }
	list := &cobra.Command{Use: "list", Short: "Find references attached to a conversation or issue", Args: cobra.NoArgs}
	list.Flags().String("chat-session", "", "Conversation UUID")
	list.Flags().String("issue", "", "Issue UUID or identifier")
	list.Flags().Bool("inherit", false, "With --issue, find the nearest coordinating ancestor reference")
	list.Flags().Bool("templates", false, "List published workspace templates with IDs, names and active revisions")
	list.MarkFlagsMutuallyExclusive("chat-session", "issue", "templates")
	list.MarkFlagsMutuallyExclusive("inherit", "templates")
	list.RunE = func(cmd *cobra.Command, _ []string) error {
		client, err := deps.NewClient(cmd)
		if err != nil {
			return err
		}
		ctx, cancel := cli.APIContext(cmd.Context())
		defer cancel()
		query := url.Values{}
		chatID, _ := cmd.Flags().GetString("chat-session")
		issueID, _ := cmd.Flags().GetString("issue")
		inherit, _ := cmd.Flags().GetBool("inherit")
		if inherit && issueID == "" {
			return fmt.Errorf("--inherit requires --issue")
		}
		if inherit {
			query.Set("inherit", "true")
		}
		if chatID != "" {
			if err := validID(chatID); err != nil {
				return err
			}
			query.Set("chat_session_id", chatID)
		}
		if issueID != "" {
			resolved, err := deps.ResolveIssue(ctx, client, issueID)
			if err != nil {
				return err
			}
			query.Set("issue_id", resolved)
		}
		var result json.RawMessage
		path := apiBase + "?" + query.Encode()
		if templates, _ := cmd.Flags().GetBool("templates"); templates {
			path = templateAPI + "?published=true"
		}
		if err := client.GetJSON(ctx, path, &result); err != nil {
			return err
		}
		return cli.PrintJSON(cmd.OutOrStdout(), result)
	}
	create := &cobra.Command{
		Use: "create", Short: "Create a workflow in the current task or chat, or a reusable template draft",
		Long: "First distinguish a requested run from a reusable template. A name alone does not choose: ask before creating either. With Mika task credentials, a reference is attached to the current issue or chat. " +
			"An issue supplies its project; for chat, pass --project from multica project list --full-id. " +
			"A repeat can return existing=true. If template_match=false, the requested revision was NOT created. Compare source_template_id/revision with the requested template. Follow next_action without starting or overwriting the old instance. " +
			"Use --template for reuse. To publish, run workflow publish <id> --version <returned-version>, then workflow get <id> --template to verify published and active_revision. Use --from-template <id> --template-revision <revision> for a run based on a published template. An explicit draft stays unpublished. Check approval flags and feedback edges. " +
			"Neither form starts execution. To apply a reference use workflow apply with its returned id and version; include proposal_for_chat_reply in the reply if returned.",
		Example: `  multica workflow create --name "Development" --project <uuid> --file graph.json
  multica workflow create --template --name "Development" --file graph.json
  # To make the workflow ready to use, provide title and description for each node. Template assignees may remain unset.
  # For a human approval gate set requires_confirmation:true on that node; wording in the description alone does not stop execution.
  {"nodes":[{"id":"design","title":"Design","description":"Describe the implementation","deliverable":"Design document","acceptance":"Reviewer approves scope","requires_confirmation":true},{"id":"build","title":"Build","description":"Implement the approved design"}],"edges":[{"id":"next","source":"design","target":"build","kind":"dependency"},{"id":"revise","source":"build","target":"design","kind":"feedback","label":"Return for design changes"}]}
  # A reference needs an assignee on each node before applying, for example {"type":"member","id":"<user UUID>"}; types: agent, member, squad.`,
		Args: cobra.NoArgs,
	}
	create.Flags().String("name", "", "Workflow name (required)")
	create.Flags().String("file", "", "Graph JSON file; use - for stdin")
	create.Flags().String("from-template", "", "Copy a published template into this workflow")
	create.Flags().Int32("template-revision", 0, "Published revision selected for this run")
	create.MarkFlagsMutuallyExclusive("from-template", "file")
	create.Flags().String("project", "", "Target project UUID for a reference")
	create.Flags().Bool("template", false, "Save a reusable workspace template draft")
	create.MarkFlagsMutuallyExclusive("template", "project")
	create.MarkFlagsMutuallyExclusive("from-template", "template")
	create.RunE = func(cmd *cobra.Command, _ []string) error {
		name, _ := cmd.Flags().GetString("name")
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("--name is required")
		}
		body := map[string]any{"name": name}
		source, _ := cmd.Flags().GetString("from-template")
		if source != "" {
			if err := validID(source); err != nil {
				return err
			}
			body["template_id"] = source
		} else {
			graph, err := inputGraph(cmd)
			if err != nil {
				return err
			}
			body["graph"] = graph
		}
		if cmd.Flags().Changed("template-revision") {
			revision, _ := cmd.Flags().GetInt32("template-revision")
			if source == "" || revision <= 0 {
				return fmt.Errorf("--template-revision requires --from-template and a positive revision")
			}
			body["template_revision"] = revision
		}
		if project, _ := cmd.Flags().GetString("project"); project != "" {
			if _, err := uuid.Parse(project); err != nil {
				return fmt.Errorf("--project requires a project UUID from multica project list")
			}
			body["project_id"] = project
		}
		path := apiBase
		if template, _ := cmd.Flags().GetBool("template"); template {
			path = templateAPI
		}
		client, err := deps.NewClient(cmd)
		if err != nil {
			return err
		}
		ctx, cancel := cli.APIContext(cmd.Context())
		defer cancel()
		var result json.RawMessage
		if err := client.PostJSON(ctx, path, body, &result); err != nil {
			return err
		}
		return cli.PrintJSON(cmd.OutOrStdout(), result)
	}
	update := &cobra.Command{Use: "update <id>", Short: "Save a graph draft, optionally apply the valid revision", Args: cobra.ExactArgs(1)}
	update.Flags().Bool("template", false, "Edit a reusable template")
	update.Flags().String("file", "", "Graph JSON file; use - for stdin (required)")
	update.Flags().String("name", "", "Reference name (omitted keeps the current name)")
	update.Flags().Bool("apply", false, "Validate and apply the draft; a started workflow picks up the revision automatically")
	update.Flags().String("summary", "", "Explain why the reference changed")
	versionFlag(update)
	update.RunE = func(cmd *cobra.Command, args []string) error {
		if err := validID(args[0]); err != nil {
			return err
		}
		version, err := expectedVersion(cmd)
		if err != nil {
			return err
		}
		graph, err := inputGraph(cmd)
		if err != nil {
			return err
		}
		body := map[string]any{"version": version, "graph": graph}
		if cmd.Flags().Changed("name") {
			name, _ := cmd.Flags().GetString("name")
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("--name cannot be empty")
			}
			body["name"] = name
		}
		summary, _ := cmd.Flags().GetString("summary")
		body["summary"] = summary
		client, err := deps.NewClient(cmd)
		if err != nil {
			return err
		}
		ctx, cancel := cli.APIContext(cmd.Context())
		defer cancel()
		var saved struct {
			Version int `json:"version"`
		}
		var result json.RawMessage
		base := documentAPI(cmd)
		if err := client.PatchJSON(ctx, base+"/"+args[0], body, &result); err != nil {
			return err
		}
		apply, _ := cmd.Flags().GetBool("apply")
		if apply {
			if err := json.Unmarshal(result, &saved); err != nil || saved.Version < 1 {
				return fmt.Errorf("draft was saved but server returned no valid version; read the document before applying")
			}
			action := "apply"
			if base == templateAPI {
				action = "publish"
			}
			if err := client.PostJSON(ctx, base+"/"+args[0]+"/"+action, map[string]any{"version": saved.Version, "summary": summary}, &result); err != nil {
				return fmt.Errorf("draft saved at version %d, but apply failed (previous applied reference unchanged): %w", saved.Version, err)
			}
		}
		return cli.PrintJSON(cmd.OutOrStdout(), result)
	}
	apply := &cobra.Command{Use: "apply <id>", Short: "Validate and apply a saved draft", Args: cobra.ExactArgs(1)}
	apply.Long = "For an authorized first execution use --start. Without it, an applied revision can still have execution_state=unconfirmed. Once started, the workflow automatically reconciles applied edits. Read back execution status for affected nodes. If the response contains proposal_for_chat_reply, include its Mermaid block in your reply."
	publish := &cobra.Command{Use: "publish <id>", Short: "Publish the saved template revision for reuse", Args: cobra.ExactArgs(1)}
	versionFlag(publish)
	publish.Flags().String("summary", "", "Explain the published revision")
	publish.RunE = func(cmd *cobra.Command, args []string) error { return writeAction(cmd, deps, args[0], "publish") }
	versionFlag(apply)
	apply.Flags().Bool("full", false, "Include all execution evidence and rework text with --start")
	apply.Flags().Bool("start", false, "Start the applied plan when the member requested execution; return the server execution receipt")
	apply.Flags().String("summary", "", "Explain why the reference changed")
	apply.RunE = func(cmd *cobra.Command, args []string) error { return writeAction(cmd, deps, args[0], "apply") }
	bind := &cobra.Command{Use: "bind <id>", Short: "Share a reference with its coordinating parent issue", Args: cobra.ExactArgs(1)}
	versionFlag(bind)
	bind.Flags().String("issue", "", "Parent issue UUID or identifier (required)")
	bind.RunE = func(cmd *cobra.Command, args []string) error { return writeAction(cmd, deps, args[0], "bind") }
	root.AddCommand(create, get, list, update, apply, publish, bind, history, executionCommand(deps))
	return root
}

func versionFlag(cmd *cobra.Command) {
	cmd.Flags().Int("version", 0, "Expected document version from get (required)")
}

func expectedVersion(cmd *cobra.Command) (int, error) {
	v, _ := cmd.Flags().GetInt("version")
	if v < 1 {
		return 0, fmt.Errorf("--version must be a positive version returned by workflow get")
	}
	return v, nil
}

func validID(id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return fmt.Errorf("invalid workflow/conversation UUID %q", id)
	}
	return nil
}

func documentAPI(cmd *cobra.Command) string {
	template, _ := cmd.Flags().GetBool("template")
	if template || cmd.Name() == "publish" {
		return templateAPI
	}
	return apiBase
}

func read(cmd *cobra.Command, deps Dependencies, id, suffix string) error {
	if err := validID(id); err != nil {
		return err
	}
	client, err := deps.NewClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	var result json.RawMessage
	if err := client.GetJSON(ctx, documentAPI(cmd)+"/"+id+suffix, &result); err != nil {
		return err
	}
	if suffix == "/execution" {
		return printExecution(cmd, client, result)
	}
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}

func writeAction(cmd *cobra.Command, deps Dependencies, id, action string) error {
	if err := validID(id); err != nil {
		return err
	}
	version, err := expectedVersion(cmd)
	if err != nil {
		return err
	}
	client, err := deps.NewClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := cli.APIContext(cmd.Context())
	defer cancel()
	body := map[string]any{"version": version}
	if action == "bind" {
		issue, _ := cmd.Flags().GetString("issue")
		if issue == "" {
			return fmt.Errorf("--issue is required")
		}
		resolved, err := deps.ResolveIssue(ctx, client, issue)
		if err != nil {
			return err
		}
		body["issue_id"] = resolved
	} else {
		body["summary"], _ = cmd.Flags().GetString("summary")
	}
	var result json.RawMessage
	if err := client.PostJSON(ctx, documentAPI(cmd)+"/"+id+"/"+action, body, &result); err != nil {
		return err
	}
	if start, _ := cmd.Flags().GetBool("start"); start {
		var applied struct {
			Hash string `json:"active_plan_hash"`
		}
		if err := json.Unmarshal(result, &applied); err != nil || applied.Hash == "" {
			return fmt.Errorf("plan applied, but the response had no plan hash; read the applied plan before starting")
		}
		if err := client.PostJSON(ctx, apiBase+"/"+id+"/execution/confirm", map[string]string{"plan_hash": applied.Hash}, &result); err != nil {
			return fmt.Errorf("plan applied; check execution status before retrying start: %w", err)
		}
		return printExecution(cmd, client, result)
	}
	return cli.PrintJSON(cmd.OutOrStdout(), result)
}

func inputGraph(cmd *cobra.Command) (json.RawMessage, error) {
	path, _ := cmd.Flags().GetString("file")
	if path == "" {
		return nil, fmt.Errorf("--file is required (use - for stdin)")
	}
	if path == "-" {
		return readGraph(cmd.InOrStdin())
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open graph: %w", err)
	}
	defer file.Close()
	return readGraph(file)
}

func readGraph(reader io.Reader) (json.RawMessage, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, maxGraphBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read graph: %w", err)
	}
	if len(raw) > maxGraphBytes {
		return nil, fmt.Errorf("graph exceeds 1 MiB")
	}
	var graph map[string]json.RawMessage
	if err := json.Unmarshal(raw, &graph); err != nil {
		return nil, fmt.Errorf("invalid graph JSON: %w", err)
	}
	for _, key := range []string{"nodes", "edges"} {
		value := strings.TrimSpace(string(graph[key]))
		if !strings.HasPrefix(value, "[") {
			return nil, fmt.Errorf("graph must contain %s as an array (pass the graph object, not the whole document)", key)
		}
	}
	return raw, nil
}
