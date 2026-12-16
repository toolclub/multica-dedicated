// `multica mr` (by AI.Coding): server-proxied GitLab merge-request actions.
// The agent's CLI calls the task-scoped proxy endpoint; the server opens the
// task's credential overlay and performs the whitelisted GitLab API call with
// the INVOKER's token. The token never enters this process — the CLI only
// carries its own mat_ task auth, which is how the server locates the task.
package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// mrTaskContextError explains the one precondition that surprises: the
// command only works inside a running agent task, because the credential
// overlay it needs lives on that task.
const mrTaskContextError = "multica mr works only inside a running agent task: the server proxies the call with the invoking user's connector credential, which is bound to the task"

var mrCmd = &cobra.Command{
	Use:   "mr",
	Short: "GitLab merge requests via the server-side proxy",
	Long: `Create, comment on, or view GitLab merge requests.

The server performs each action with the invoking user's stored connector
credential; the token never enters the agent process. Requires the task to
run on an agent whose connector requirements are satisfied.`,
	SilenceUsage: true,
}

var mrCreateCmd = &cobra.Command{
	Use:   "create <project> <source-branch> <target-branch> <title>",
	Short: "Create a merge request",
	Args:  cobra.ExactArgs(4),
	RunE: func(cmd *cobra.Command, args []string) error {
		desc, _ := cmd.Flags().GetString("description")
		out, err := mrProxyCall(cmd, map[string]any{
			"action":        "create",
			"project":       args[0],
			"source_branch": args[1],
			"target_branch": args[2],
			"title":         args[3],
			"description":   desc,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "merge request !%v created\n%v\n", out["mr_iid"], out["url"])
		return nil
	},
}

var mrCommentCmd = &cobra.Command{
	Use:   "comment <project> <mr-iid>",
	Short: "Comment on a merge request (body from --message or stdin)",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		body, _ := cmd.Flags().GetString("message")
		if body == "" {
			raw, err := io.ReadAll(os.Stdin)
			if err != nil {
				return fmt.Errorf("read stdin: %w", err)
			}
			body = strings.TrimSpace(string(raw))
		}
		if body == "" {
			return fmt.Errorf("comment body is required: use --message or pipe stdin")
		}
		iid, err := parseMRIID(args[1])
		if err != nil {
			return err
		}
		if _, err := mrProxyCall(cmd, map[string]any{
			"action":  "comment",
			"project": args[0],
			"mr_iid":  iid,
			"body":    body,
		}); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "commented on !%s\n", args[1])
		return nil
	},
}

var mrViewCmd = &cobra.Command{
	Use:   "view <project> <mr-iid>",
	Short: "View a merge request's state and URL",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		iid, err := parseMRIID(args[1])
		if err != nil {
			return err
		}
		out, err := mrProxyCall(cmd, map[string]any{
			"action":  "view",
			"project": args[0],
			"mr_iid":  iid,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "!%v %v\n%v\n", out["mr_iid"], out["state"], out["url"])
		return nil
	},
}

func init() {
	mrCreateCmd.Flags().String("description", "", "merge request description")
	mrCommentCmd.Flags().String("message", "", "comment body (stdin when omitted)")
	mrCmd.AddCommand(mrCreateCmd, mrCommentCmd, mrViewCmd)
}

// mrProxyCall posts to the daemon task endpoint. Task identity comes from the
// daemon-managed execution context (MULTICA_TASK_ID + mat_ token) — outside a
// task there is no overlay to proxy with.
func mrProxyCall(cmd *cobra.Command, body map[string]any) (map[string]any, error) {
	taskID := os.Getenv("MULTICA_TASK_ID")
	if taskID == "" {
		return nil, fmt.Errorf("%s", mrTaskContextError)
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := client.PostJSON(cmd.Context(), "/api/daemon/tasks/"+taskID+"/gitlab/mr", body, &out); err != nil {
		return nil, fmt.Errorf("gitlab proxy: %w", err)
	}
	return out, nil
}

func parseMRIID(s string) (int, error) {
	s = strings.TrimPrefix(s, "!")
	var iid int
	if _, err := fmt.Sscanf(s, "%d", &iid); err != nil || iid <= 0 {
		return 0, fmt.Errorf("invalid merge request iid %q", s)
	}
	return iid, nil
}
