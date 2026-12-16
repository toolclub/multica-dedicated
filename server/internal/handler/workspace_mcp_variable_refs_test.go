package handler

import (
	"context"
	"errors"
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
)

// A reference that lives only in a workspace MCP server bound to the agent must
// resolve too: those servers are merged into the agent's mcp_config at claim, so
// an unresolvable name there has to refuse the enqueue instead of reaching the
// runtime as a literal "$NAME" (spec C-7/C-15).
func TestBuildTaskOverlayIncludesBoundWorkspaceMcpRefs(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	ctx := context.Background()
	userUUID := util.MustParseUUID(testUserID)

	agentID := dbfx.Agent(t, "ws-mcp-ref-agent", handlerTestRuntimeID(t))

	var serverID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace_mcp_server (workspace_id, name, config, created_by)
		VALUES ($1, 'bound-ref-server', '{"url":"https://x/mcp","headers":{"Authorization":"Bearer $WS_MCP_TOKEN"}}'::jsonb, $2)
		RETURNING id
	`, testWorkspaceID, testUserID).Scan(&serverID); err != nil {
		t.Fatalf("insert workspace mcp server: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`INSERT INTO agent_mcp_server (agent_id, server_id, enabled) VALUES ($1, $2, TRUE)`,
		agentID, serverID); err != nil {
		t.Fatalf("bind mcp server: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_mcp_server WHERE agent_id = $1`, agentID)
		testPool.Exec(context.Background(), `DELETE FROM workspace_mcp_server WHERE id = $1`, serverID)
	})

	agent, err := testHandler.Queries.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}

	// Not configured yet: the enqueue must fail closed and name the variable.
	_, _, err = testHandler.Variables.BuildTaskOverlay(ctx, userUUID, agent)
	var missing *variables.MissingVariableError
	if !errors.As(err, &missing) {
		t.Fatalf("expected MissingVariableError, got %v", err)
	}
	found := false
	for _, n := range missing.Missing {
		if n == "WS_MCP_TOKEN" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing list %v does not name WS_MCP_TOKEN", missing.Missing)
	}

	// Configured: it resolves and lands in the overlay, so the claim path can
	// substitute it into the bound server's headers.
	if _, err := testHandler.Variables.SetVariable(ctx, userUUID, "WS_MCP_TOKEN", "ws-token-value", nil, userUUID); err != nil {
		t.Fatalf("set variable: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM user_variable WHERE user_id = $1`, testUserID)
	})

	overlay, _, err := testHandler.Variables.BuildTaskOverlay(ctx, userUUID, agent)
	if err != nil {
		t.Fatalf("overlay with configured value: %v", err)
	}
	if overlay == nil || overlay.Credentials["WS_MCP_TOKEN"] != "ws-token-value" {
		t.Fatalf("overlay = %+v, want WS_MCP_TOKEN resolved", overlay)
	}
}
