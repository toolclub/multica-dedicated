package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/variables"
)

func TestClaimTaskSubstitutesVariablesWithoutAppsOverlay(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	withComposioMCPAppsFlag(t, testHandler, true)
	runtime := setupWorkspaceMcpClaimFixture(t, t.Context(), "variable overlay", `{"mcpServers":{"mine":{"command":"example","env":{"TOKEN":"$MCP_TOKEN","RESERVED":"$GITLAB_TOKEN"}}}}`)
	creds, err := testHandler.Variables.SealOverlay(&variables.Overlay{Credentials: map[string]string{
		"MCP_TOKEN": "member-value", variables.GitLabTokenName: "not-for-mcp",
	}})
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET runtime_credential_overlay=$1, runtime_mcp_overlay=$2 WHERE runtime_id=$3 AND status='queued'`,
		creds, `{"mcpServers":{"multica_apps":{"type":"http","url":"https://apps.example/mcp"}}}`, runtime)
	status, task, _ := claimTaskForTest(t, runtime)
	if status != http.StatusOK || task == nil || task.Agent == nil || !task.Agent.AppsOverlayMerged {
		t.Fatalf("missing apps overlay in claim, status=%d", status)
	}
	assertJSONEqual(t, task.Agent.McpConfigWithoutApps, `{"mcpServers":{"mine":{"command":"example","env":{"TOKEN":"member-value","RESERVED":"$GITLAB_TOKEN"}}}}`)
}
