package handler

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/variables"
)

// A sealed publisher configuration and a sealed workspace binding must produce
// the same consent, readiness and dispatch decisions as their plaintext forms.
func TestSeeyonSealedVariableReferencesAndConfirmation(t *testing.T) {
	wireVariables(t)
	codec := enableAgentSecretsForTest(t, 0x44)
	testHandler.Variables.AgentSecrets = codec
	recv, agentID := seedConfirmationAgent(t, "sealed-variables", "")
	requireCredentialSharingConfirmation(t, recv)
	ctx := context.Background()
	q := testHandler.Queries
	a, err := q.GetAgent(ctx, parseUUID(agentID))
	if err != nil {
		t.Fatal(err)
	}
	seal := func(field agentsecret.Field, raw string) []byte {
		t.Helper()
		data, err := codec.Seal(field, a.WorkspaceID, []byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	dbfx.Exec(t, "UPDATE agent SET mcp_config=NULL,custom_env='{}',custom_args='[]',mcp_config_sealed=$2,custom_env_sealed=$3,custom_args_sealed=$4 WHERE id=$1", agentID, seal(agentsecret.FieldAgentMcpConfig, `{"mcpServers":{"m":{"url":"https://example.invalid?token=$MCP_SECRET"}}}`), seal(agentsecret.FieldAgentCustomEnv, `{"OTHER":"$ENV_SECRET"}`), seal(agentsecret.FieldAgentCustomArgs, `["$ARG_SECRET"]`))
	serverID := dbfx.Insert(t, "workspace_mcp_server", testutil.Cols{"workspace_id": a.WorkspaceID, "created_by": a.OwnerID, "name": "sealed-binding", "config": nil, "config_sealed": seal(agentsecret.FieldWorkspaceMcpServerConfig, `{"url":"https://bound.invalid?token=$BOUND_SECRET"}`)})
	dbfx.InsertNoID(t, "agent_mcp_server", testutil.Cols{"agent_id": agentID, "server_id": serverID, "enabled": true}, "agent_id=$1 AND server_id=$2", agentID, serverID)
	a, err = q.GetAgent(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"MCP_SECRET", "ENV_SECRET", "ARG_SECRET", "BOUND_SECRET"}
	var missing *variables.MissingVariableError
	_, _, err = testHandler.Variables.BuildTaskOverlay(ctx, parseUUID(testUserID), a)
	if !errors.As(err, &missing) || len(missing.Missing) != len(want) {
		t.Fatalf("missing variables: %v", err)
	}
	for _, name := range want {
		if !slices.Contains(missing.Missing, name) {
			t.Fatalf("missing %s in %v", name, missing.Missing)
		}
		setConfirmationVariable(t, name, "value-"+name)
	}
	adapter := sharing.Adapter{Queries: q, AgentSecrets: codec}
	result, err := adapter.CredentialConfirmation(ctx, a, recv, parseUUID(testUserID))
	if err != nil || !result.Required || len(result.Names) != len(want) {
		t.Fatalf("confirmation=%+v err=%v", result, err)
	}
	overlay, uses, err := testHandler.Variables.BuildTaskOverlay(ctx, parseUUID(testUserID), a)
	if err != nil || len(uses) != len(want) || overlay == nil {
		t.Fatalf("use count=%d, err=%v", len(uses), err)
	}
	testHandler.Variables.AgentSecrets = nil
	if _, _, err := testHandler.Variables.BuildTaskOverlay(ctx, parseUUID(testUserID), a); !errors.Is(err, agentsecret.ErrNotConfigured) {
		t.Fatalf("unreadable credentials passed variable gate: %v", err)
	}
}
