package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	plaza "github.com/multica-ai/multica/server/internal/seeyon/agents"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSeeyonPlazaMCPUsesEnabledBindingsAndNativePrecedence(t *testing.T) {
	if testHandler == nil {
		t.Skip("managed database required")
	}
	ctx := context.Background()
	runtime := createClaimReclaimRuntime(t, ctx, "plaza MCP source")
	agentID, _ := createClaimReclaimAgentAndIssue(t, ctx, runtime, "plaza MCP source")
	bound := createWorkspaceMcpServerForTest(t, "plaza-bound", `{"url":"https://shared.example/mcp"}`)
	disabled := createWorkspaceMcpServerForTest(t, "plaza-disabled", `{"url":"https://disabled.example/mcp"}`)
	createWorkspaceMcpServerForTest(t, "plaza-unbound", `{"url":"https://unbound.example/mcp"}`)
	for _, id := range []string{bound, disabled} {
		if err := testHandler.Queries.AddAgentMcpServer(ctx, db.AddAgentMcpServerParams{AgentID: parseUUID(agentID), ServerID: parseUUID(id)}); err != nil {
			t.Fatal(err)
		}
		dbfx.Cleanup(t, `DELETE FROM agent_mcp_server WHERE agent_id=$1 AND server_id=$2`, agentID, id)
	}
	if _, err := testHandler.Queries.SetAgentMcpServerEnabled(ctx, db.SetAgentMcpServerEnabledParams{AgentID: parseUUID(agentID), ServerID: parseUUID(disabled), Enabled: false}); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, `UPDATE agent SET mcp_config=$2 WHERE id=$1`, agentID, []byte(`{"mcp":{"own":{"command":"local-mcp"},"plaza-bound":{"url":"https://own.example/mcp"}}}`))
	agent, err := testHandler.Queries.GetAgent(ctx, parseUUID(agentID))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := testHandler.seeyonPlazaMCP(ctx, agent)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err = json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	var own struct {
		URL string `json:"url"`
	}
	if err = json.Unmarshal(config.Servers["plaza-bound"], &own); err != nil {
		t.Fatal(err)
	}
	if len(config.Servers) != 2 || own.URL != "https://own.example/mcp" || config.Servers["own"] == nil {
		t.Fatalf("unexpected source MCP inventory: %s", raw)
	}
}

func TestSeeyonPlazaInstalledCapabilitiesReachNormalDaemonClaim(t *testing.T) {
	if testHandler == nil {
		t.Skip("managed database required")
	}
	wireVariables(t)
	ctx := context.Background()
	source, runtime, daemon := createRuntimeGuardAgent(t, ctx)
	dbfx.Exec(t, `UPDATE agent SET instructions='Use the assigned capabilities.',mcp_config=$2 WHERE id=$1`, source, []byte(`{"mcpServers":{"docs":{"url":"https://docs.example/mcp","headers":{"Authorization":"Bearer $DOCS_TOKEN"}}}}`))
	dbfx.Exec(t, `UPDATE agent_runtime SET metadata=$2 WHERE id=$1`, runtime, []byte(`{"capabilities":["seeyon-agent-memory-v2"]}`))
	skill := dbfx.Insert(t, "skill", testutil.Cols{"workspace_id": testWorkspaceID, "created_by": testUserID, "name": "plaza-review-" + plaza.NewID(), "description": "Review test evidence", "content": "Review evidence before changing code.", "config": []byte(`{}`)})
	dbfx.Insert(t, "skill_file", testutil.Cols{"skill_id": skill, "path": "references/check.md", "content": "Verify the test result."})
	if err := testHandler.Queries.AddAgentSkill(ctx, db.AddAgentSkillParams{AgentID: parseUUID(source), SkillID: parseUUID(skill)}); err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, `DELETE FROM agent_skill WHERE skill_id=$1`, skill)
	h := *testHandler
	h.ConfigureSeeyonAgents(testPool)
	host := h.SeeyonAgents.Host.(*plaza.PlatformHost)
	actor := plaza.Actor{UserID: testUserID, WorkspaceID: testWorkspaceID, Human: true}
	exported, err := host.AuthorizeSelection(httptest.NewRequest("POST", "/", nil), actor, plaza.Selection{WorkspaceID: testWorkspaceID, RuntimeID: runtime, SourceID: source, PersonalSkills: true}, "export")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := plaza.EmbeddedBootstrap()
	if err != nil {
		t.Fatal(err)
	}
	pack := plaza.Package{Format: plaza.PackageFormat, Agent: exported.Blueprint, Files: exported.PlatformFiles, Requirements: plaza.Requirements{ProductLine: "v8", ComposeVersion: bootstrap.Version, NodeMajor: 18, Platforms: []string{"linux"}, Providers: []string{"opencode"}}}
	publication := plaza.Operation{ID: plaza.NewID(), OwnerID: testUserID, WorkspaceID: testWorkspaceID, Kind: "export", State: "awaiting_review", Selection: plaza.Selection{Name: "Native claim publication " + plaza.NewID(), RequestKey: plaza.NewID(), SourceID: source}, Context: plaza.Context{OwnerName: "Test publisher"}}
	if _, _, err = h.SeeyonAgentStore.CreateOperation(ctx, publication); err != nil {
		t.Fatal(err)
	}
	release, err := h.SeeyonAgentStore.Publish(ctx, publication, pack)
	if err != nil {
		t.Fatal(err)
	}
	publication, err = h.SeeyonAgentStore.Operation(ctx, publication.ID)
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_operation WHERE id=$1`, publication.ID)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_listing WHERE id=$1`, publication.Selection.ListingID)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_release WHERE id=$1`, release)
	op := plaza.Operation{ID: plaza.NewID(), OwnerID: testUserID, WorkspaceID: testWorkspaceID, Kind: "install", State: "installed", ReleaseID: release, Selection: plaza.Selection{WorkspaceID: testWorkspaceID, RuntimeID: runtime, Name: "Native claim installed " + plaza.NewID(), ListingID: publication.Selection.ListingID, RequestKey: plaza.NewID()}, Context: plaza.Context{DaemonID: daemon}}
	if _, _, err = h.SeeyonAgentStore.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	id, err := host.Register(ctx, actor, op, pack, plaza.Receipt{ResolvedRoot: t.TempDir(), PackageSHA256: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, `DELETE FROM agent WHERE id=$1`, id)
	dbfx.Cleanup(t, `DELETE FROM agent_skill WHERE agent_id=$1`, id)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_operation WHERE id=$1`, op.ID)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_installation WHERE agent_id=$1`, id)
	dbfx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE agent_id=$1`, id)
	session := dbfx.ChatSession(t, id)
	task := dbfx.Task(t, id, testutil.Cols{"runtime_id": runtime, "chat_session_id": session, "originator_user_id": testUserID, "accountable_user_id": testUserID})
	overlay, err := h.Variables.SealOverlay(&variables.Overlay{Credentials: map[string]string{"DOCS_TOKEN": "recipient-docs-value"}})
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET runtime_credential_overlay=$2 WHERE id=$1`, task, overlay)
	req := newDaemonTokenRequest(http.MethodPost, "/api/daemon/runtimes/"+runtime+"/tasks/claim", nil, testWorkspaceID, daemon)
	req = withURLParam(req, "runtimeId", runtime)
	req.Header.Set("X-Client-Capabilities", "seeyon-agent-memory-v2")
	var response struct {
		Task *AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, h.ClaimTaskByRuntime, req).Want(http.StatusOK).JSON(&response)
	if response.Task == nil || response.Task.Agent == nil {
		t.Fatal("normal claim has no agent")
	}
	found := false
	for _, assigned := range response.Task.Agent.Skills {
		if assigned.ID == skill {
			found = len(assigned.Files) == 1 && assigned.Files[0].Path == "references/check.md" && assigned.Files[0].Content == "Verify the test result."
		}
	}
	if !found {
		t.Fatal("normal claim omitted the installed skill or its supporting file")
	}
	if !strings.Contains(string(response.Task.Agent.McpConfig), "Bearer recipient-docs-value") || strings.Contains(string(response.Task.Agent.McpConfig), "$DOCS_TOKEN") {
		t.Fatal("normal claim did not resolve the installer's MCP variable")
	}
}
