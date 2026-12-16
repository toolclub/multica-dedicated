package main

import (
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/seeyon/taskidentity"
)

const taskIdentityStopMessage = "Stop and report this task credential failure to the task operator. Do not unset task variables or sign in with a personal account."

var seeyonTaskIdentity *taskidentity.Identity
var seeyonTaskIdentityErr error

// Resolve task process ancestry before a command can load the runtime owner's configuration.
func prepareSeeyonTaskIdentity() {
	seeyonTaskIdentity, seeyonTaskIdentityErr = taskidentity.Resolve()
	if seeyonTaskIdentityErr == nil && seeyonTaskIdentity != nil {
		seeyonTaskIdentityErr = restoreSeeyonTaskEnvironment(seeyonTaskIdentity)
	}
}

func restoreSeeyonTaskEnvironment(identity *taskidentity.Identity) error {
	values := map[string]string{
		"MULTICA_TOKEN":        identity.Token,
		"MULTICA_SERVER_URL":   identity.ServerURL,
		"MULTICA_WORKSPACE_ID": identity.WorkspaceID,
		"MULTICA_AGENT_ID":     identity.AgentID,
		"MULTICA_TASK_ID":      identity.TaskID,
		cli.TaskConfigRootEnv:  identity.ConfigRoot,
	}
	for key, value := range values {
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("could not restore task credential context")
		}
	}
	return nil
}

func enforceSeeyonTaskIdentity(cmd *cobra.Command, _ []string) error {
	// These commands do not load credentials or perform task API operations.
	if cmd.Name() == "help" || cmd == versionCmd {
		return nil
	}
	if seeyonTaskIdentityErr != nil {
		return refuseSeeyonTaskIdentity("identity resolution failed")
	}
	identity := seeyonTaskIdentity
	if identity == nil {
		return nil
	}
	for _, flag := range []struct{ name, expected string }{
		{"server-url", identity.ServerURL},
		{"workspace-id", identity.WorkspaceID},
		{"profile", ""},
	} {
		if !cmd.Flags().Changed(flag.name) {
			continue
		}
		value, _ := cmd.Flags().GetString(flag.name)
		if flag.name == "server-url" {
			value = normalizeAPIBaseURL(value)
		}
		expected := flag.expected
		if flag.name == "server-url" {
			expected = normalizeAPIBaseURL(expected)
		}
		if strings.TrimSpace(value) != expected {
			return refuseSeeyonTaskIdentity("conflicting " + flag.name + " flag")
		}
	}
	// Restore again immediately before execution so every authentication entry
	// point, including repository checkout, consumes the authoritative identity.
	if err := restoreSeeyonTaskEnvironment(identity); err != nil {
		return refuseSeeyonTaskIdentity("identity restoration failed")
	}
	return nil
}

func refuseSeeyonTaskIdentity(reason string) error {
	taskID, agentID := "", ""
	if seeyonTaskIdentity != nil {
		taskID, agentID = seeyonTaskIdentity.TaskID, seeyonTaskIdentity.AgentID
	}
	slog.Warn("task identity refused", "task", taskID, "agent", agentID, "reason", reason)
	return fmt.Errorf("task credential context rejected: %s. %s", reason, taskIdentityStopMessage)
}
