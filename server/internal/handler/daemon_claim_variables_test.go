package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/variables"
)

// Instruction references reach the daemon as process environment entries;
// config references are substituted into the config before it is sent; and a
// name the member configured but the agent never references in its
// instructions must not become an environment variable (spec C-8/C-9/C-15).
func TestClaimTaskSubstitutesConfigAndScopesEnvToInstructionRefs(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	ctx := context.Background()

	runtimeID := createClaimReclaimRuntime(t, ctx, "claim variables runtime")
	dbfx.Exec(t, "UPDATE agent_runtime SET daemon_id=$2 WHERE id=$1", runtimeID, "ws-variables-daemon")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "claim variables agent")

	if _, err := testPool.Exec(ctx, `
		UPDATE agent
		SET instructions = 'deploy with $CLI_TOKEN',
		    mcp_config = '{"mcpServers":{"gl":{"env":{"TOKEN":"$MCP_TOKEN"}}}}'::jsonb,
		    custom_env = '{"WRAPPED":"$ENV_TOKEN"}'::jsonb,
		    custom_args = '["--auth","$ARG_TOKEN"]'::jsonb
		WHERE id = $1
	`, agentID); err != nil {
		t.Fatalf("set agent config: %v", err)
	}

	var taskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority)
		VALUES ($1, $2, $3, 'queued', 0)
		RETURNING id
	`, agentID, runtimeID, issueID).Scan(&taskID); err != nil {
		t.Fatalf("create task: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, taskID) })

	sealed, err := testHandler.Variables.SealOverlay(&variables.Overlay{Credentials: map[string]string{
		"CLI_TOKEN": "cli-value",
		"MCP_TOKEN": "mcp-value",
		"ENV_TOKEN": "env-value",
		"ARG_TOKEN": "arg-value",
		"UNUSED":    "must-not-leak",
	}})
	if err != nil {
		t.Fatalf("seal overlay: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`UPDATE agent_task_queue SET runtime_credential_overlay = $1 WHERE id = $2`, sealed, taskID); err != nil {
		t.Fatalf("set overlay: %v", err)
	}

	w := httptest.NewRecorder()
	req := newDaemonTokenRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil, testWorkspaceID, "ws-variables-daemon")
	req = withURLParam(req, "runtimeId", runtimeID)
	testHandler.ClaimTaskByRuntime(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ClaimTaskByRuntime: %d %s", w.Code, w.Body.String())
	}
	var claimResp struct {
		Task *AgentTaskResponse `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &claimResp); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	if claimResp.Task == nil || claimResp.Task.Agent == nil {
		t.Fatalf("missing task agent: %s", w.Body.String())
	}

	// Only the instruction-referenced name is exported to the environment.
	creds := claimResp.Task.ConnectorCredentials
	if len(creds) != 1 || creds["CLI_TOKEN"] != "cli-value" {
		t.Fatalf("connector_credentials = %v, want only CLI_TOKEN", creds)
	}
	if _, leaked := creds["UNUSED"]; leaked {
		t.Fatal("an unreferenced variable reached the environment")
	}

	// Config references are substituted with the member's values.
	agent := claimResp.Task.Agent
	if got := string(agent.McpConfig); !strings.Contains(got, "mcp-value") || strings.Contains(got, "$MCP_TOKEN") {
		t.Fatalf("mcp_config not substituted: %s", got)
	}
	if agent.CustomEnv["WRAPPED"] != "env-value" {
		t.Fatalf("custom_env not substituted: %v", agent.CustomEnv)
	}
	if len(agent.CustomArgs) != 2 || agent.CustomArgs[1] != "arg-value" {
		t.Fatalf("custom_args not substituted: %v", agent.CustomArgs)
	}
}

// The reserved deployment credential never reaches agent-authored configuration
// through substitution, while it still reaches the process environment (the
// GIT_ASKPASS channel consumes it there). This is the claim-time half of spec
// CB-3; variables.Substitute holds the name-level rule.
func TestClaimTaskExcludesReservedTokenFromConfigSubstitution(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	ctx := context.Background()

	runtimeID := createClaimReclaimRuntime(t, ctx, "claim reserved token runtime")
	dbfx.Exec(t, "UPDATE agent_runtime SET daemon_id=$2 WHERE id=$1", runtimeID, "ws-reserved-token-daemon")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "claim reserved token agent")

	if _, err := testPool.Exec(ctx, `
		UPDATE agent
		SET instructions = 'use $GITLAB_TOKEN and $OTHER_TOKEN',
		    mcp_config = '{"mcpServers":{"gl":{"env":{"TOKEN":"$GITLAB_TOKEN","OTHER":"$OTHER_TOKEN"}}}}'::jsonb,
		    custom_env = '{"WRAPPED":"$GITLAB_TOKEN"}'::jsonb,
		    custom_args = '["--auth","$GITLAB_TOKEN"]'::jsonb
		WHERE id = $1
	`, agentID); err != nil {
		t.Fatalf("set agent config: %v", err)
	}

	var taskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority)
		VALUES ($1, $2, $3, 'queued', 0)
		RETURNING id
	`, agentID, runtimeID, issueID).Scan(&taskID); err != nil {
		t.Fatalf("create task: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, taskID) })

	sealed, err := testHandler.Variables.SealOverlay(&variables.Overlay{Credentials: map[string]string{
		variables.GitLabTokenName: "glpat-secret",
		"OTHER_TOKEN":             "other-secret",
	}})
	if err != nil {
		t.Fatalf("seal overlay: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`UPDATE agent_task_queue SET runtime_credential_overlay = $1 WHERE id = $2`, sealed, taskID); err != nil {
		t.Fatalf("set overlay: %v", err)
	}

	w := httptest.NewRecorder()
	req := newDaemonTokenRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil, testWorkspaceID, "ws-reserved-token-daemon")
	req = withURLParam(req, "runtimeId", runtimeID)
	testHandler.ClaimTaskByRuntime(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ClaimTaskByRuntime: %d %s", w.Code, w.Body.String())
	}
	var claimResp struct {
		Task *AgentTaskResponse `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &claimResp); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	if claimResp.Task == nil || claimResp.Task.Agent == nil {
		t.Fatalf("missing task agent: %s", w.Body.String())
	}

	// Process environment keeps the reserved value: ASKPASS/proxy is its channel.
	creds := claimResp.Task.ConnectorCredentials
	if creds[variables.GitLabTokenName] != "glpat-secret" {
		t.Fatalf("connector_credentials lost the reserved value: %v", creds)
	}
	agent := claimResp.Task.Agent
	if got := string(agent.McpConfig); strings.Contains(got, "glpat-secret") {
		t.Fatalf("reserved token substituted into mcp_config: %s", got)
	} else if !strings.Contains(got, "$"+variables.GitLabTokenName) || !strings.Contains(got, "other-secret") {
		t.Fatalf("mcp_config = %s, want reserved literal and the other substitution", got)
	}
	if agent.CustomEnv["WRAPPED"] != "$"+variables.GitLabTokenName {
		t.Fatalf("custom_env = %v, want the reserved literal", agent.CustomEnv)
	}
	if len(agent.CustomArgs) != 2 || agent.CustomArgs[1] != "$"+variables.GitLabTokenName {
		t.Fatalf("custom_args = %v, want the reserved literal", agent.CustomArgs)
	}
}
