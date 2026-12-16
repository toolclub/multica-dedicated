package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/seeyon/taskidentity"
)

func taskIdentityFixture(t *testing.T) *taskidentity.Identity {
	t.Helper()
	previous, previousErr := seeyonTaskIdentity, seeyonTaskIdentityErr
	t.Cleanup(func() { seeyonTaskIdentity, seeyonTaskIdentityErr = previous, previousErr })
	for _, key := range []string{"MULTICA_TOKEN", "MULTICA_SERVER_URL", "MULTICA_WORKSPACE_ID", "MULTICA_AGENT_ID", "MULTICA_TASK_ID", cli.TaskConfigRootEnv} {
		t.Setenv(key, "")
	}
	id := &taskidentity.Identity{Token: "mat_task_identity_sentinel", ServerURL: "https://task.invalid", WorkspaceID: "task-workspace", AgentID: "task-agent", TaskID: "task-id", ConfigRoot: t.TempDir()}
	seeyonTaskIdentity, seeyonTaskIdentityErr = id, nil
	return id
}

func taskIdentityCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "probe"}
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	return cmd
}

func TestSeeyonTaskIdentityRestoresAllAuthenticationInputs(t *testing.T) {
	id := taskIdentityFixture(t)
	cmd := taskIdentityCommand()
	for _, key := range []string{"MULTICA_TOKEN", "MULTICA_SERVER_URL", "MULTICA_WORKSPACE_ID", "MULTICA_AGENT_ID", "MULTICA_TASK_ID", cli.TaskConfigRootEnv} {
		t.Setenv(key, "owner-or-cleared-context")
	}
	if err := enforceSeeyonTaskIdentity(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if got := resolveToken(cmd); got != id.Token {
		t.Fatal("token did not restore task identity")
	}
	if got := resolveWorkspaceID(cmd); got != id.WorkspaceID {
		t.Fatalf("workspace = %q", got)
	}
	if got := tryResolveServerURL(cmd); got != id.ServerURL {
		t.Fatalf("server = %q", got)
	}
	client, err := newAPIClient(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if client.AgentID != id.AgentID || client.TaskID != id.TaskID {
		t.Fatal("API client lost authoritative agent/task")
	}
	if err := requireHumanLocalCommand("login"); err == nil {
		t.Fatal("task identity allowed personal login")
	}
}

func TestSeeyonTaskIdentityRejectsConflictingFlags(t *testing.T) {
	for _, flag := range []string{"server-url", "workspace-id", "profile"} {
		t.Run(flag, func(t *testing.T) {
			id := taskIdentityFixture(t)
			cmd := taskIdentityCommand()
			if err := cmd.Flags().Set(flag, "other"); err != nil {
				t.Fatal(err)
			}
			err := enforceSeeyonTaskIdentity(cmd, nil)
			if err == nil || !strings.Contains(err.Error(), "Stop and report") {
				t.Fatalf("error = %v", err)
			}
			if strings.Contains(err.Error(), id.Token) || strings.Contains(err.Error(), "other") {
				t.Fatal("refusal exposed supplied values")
			}
		})
	}
}

func TestSeeyonTaskIdentityAllowsMatchingFlags(t *testing.T) {
	id := taskIdentityFixture(t)
	cmd := taskIdentityCommand()
	for key, value := range map[string]string{"server-url": id.ServerURL, "workspace-id": id.WorkspaceID, "profile": ""} {
		if err := cmd.Flags().Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := enforceSeeyonTaskIdentity(cmd, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSeeyonTaskIdentityRefusalAndReadOnlyCommands(t *testing.T) {
	taskIdentityFixture(t)
	seeyonTaskIdentityErr = errors.New("private diagnostic mat_secret")
	err := enforceSeeyonTaskIdentity(taskIdentityCommand(), nil)
	if err == nil || strings.Contains(err.Error(), "mat_secret") {
		t.Fatalf("unsafe error: %v", err)
	}
	for _, cmd := range []*cobra.Command{{Use: "help"}, versionCmd} {
		if err := enforceSeeyonTaskIdentity(cmd, nil); err != nil {
			t.Fatalf("%s: %v", cmd.Name(), err)
		}
	}
}

func TestSeeyonTaskIdentityHumanCommandPreservesEnvironment(t *testing.T) {
	taskIdentityFixture(t)
	seeyonTaskIdentity = nil
	t.Setenv("MULTICA_TOKEN", "mul_human_sentinel")
	if err := enforceSeeyonTaskIdentity(taskIdentityCommand(), nil); err != nil {
		t.Fatal(err)
	}
	if got := resolveToken(taskIdentityCommand()); got != "mul_human_sentinel" {
		t.Fatal("human credential changed")
	}
}

func TestSeeyonTaskIdentityGuardRunsBeforeCommandBody(t *testing.T) {
	taskIdentityFixture(t)
	ran := false
	root := &cobra.Command{Use: "multica", PersistentPreRunE: enforceSeeyonTaskIdentity, SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().String("workspace-id", "", "")
	root.PersistentFlags().String("server-url", "", "")
	root.PersistentFlags().String("profile", "", "")
	root.AddCommand(&cobra.Command{Use: "probe", Run: func(_ *cobra.Command, _ []string) { ran = true }})
	root.SetArgs([]string{"--workspace-id", "foreign", "probe"})
	if err := root.Execute(); err == nil {
		t.Fatal("inherited conflicting workspace flag accepted")
	}
	if ran {
		t.Fatal("command body ran despite identity conflict")
	}
}

func TestSeeyonTaskAuthStatusFailureStopsWithoutPersonalLogin(t *testing.T) {
	id := taskIdentityFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+id.Token {
			t.Error("auth status used a different credential")
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	id.ServerURL = server.URL
	cmd := taskIdentityCommand()
	if err := enforceSeeyonTaskIdentity(cmd, nil); err != nil {
		t.Fatal(err)
	}
	err := runAuthStatus(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "Stop and report") || strings.Contains(err.Error(), "multica login") {
		t.Fatalf("unexpected auth recovery: %v", err)
	}
	if strings.Contains(err.Error(), id.Token) {
		t.Fatal("auth failure exposed task token")
	}
}
