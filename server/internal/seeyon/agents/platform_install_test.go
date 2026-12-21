package agents

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestPlatformExportInstallAndNativeSkillBindings(t *testing.T) {
	h, fx, actor, runtime, daemon := hostFixture(t)
	ctx := context.Background()
	h.Tasks = &service.TaskService{Queries: h.Queries}
	source := fx.Agent(t, "Platform capability source", runtime, testutil.Cols{"runtime_mode": "local", "mcp_config": []byte(`{"mcpServers":{"docs":{"url":"https://docs.example/mcp","headers":{"Authorization":"Bearer publisher-secret"}}}}`), "instructions": "Use the assigned capabilities."})
	skill, err := h.Queries.CreateSkill(ctx, db.CreateSkillParams{Visibility: "workspace", VisibleTo: []pgtype.UUID{}, WorkspaceID: memoryUUID(actor.WorkspaceID), CreatedBy: memoryUUID(actor.UserID), Name: "source-review", Description: "Review source evidence", Content: "# Review\nCheck source evidence.", Config: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		fx.Exec(t, `DELETE FROM agent_skill WHERE skill_id IN (SELECT id FROM skill WHERE workspace_id=$1)`, actor.WorkspaceID)
		fx.Exec(t, `DELETE FROM skill_file WHERE skill_id IN (SELECT id FROM skill WHERE workspace_id=$1)`, actor.WorkspaceID)
		fx.Exec(t, `DELETE FROM skill WHERE workspace_id=$1`, actor.WorkspaceID)
	})
	if err = h.Queries.AddAgentSkill(ctx, db.AddAgentSkillParams{AgentID: memoryUUID(source), SkillID: skill.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.Queries.UpsertSkillFile(ctx, db.UpsertSkillFileParams{SkillID: skill.ID, Path: "references/checks.md", Content: "Verify errors."}); err != nil {
		t.Fatal(err)
	}
	exported, err := h.AuthorizeSelection(httptest.NewRequest("POST", "/", nil), actor, Selection{WorkspaceID: actor.WorkspaceID, RuntimeID: runtime, SourceID: source, PersonalSkills: true}, "export")
	if err != nil {
		t.Fatal(err)
	}
	if len(exported.Blueprint.Skills) != 1 || len(exported.Blueprint.MCP) != 1 || strings.Contains(string(exported.Blueprint.MCP["docs"]), "publisher-secret") {
		t.Fatal("source capabilities were lost or credentials were copied")
	}
	pack := packageFixture()
	pack.Agent = exported.Blueprint
	pack.Files = exported.PlatformFiles
	if _, _, err = EncodePackage(pack); err != nil {
		t.Fatal(err)
	}
	op := Operation{ID: NewID(), OwnerID: actor.UserID, WorkspaceID: actor.WorkspaceID, Kind: "install", State: "installed", ReleaseID: NewID(), Selection: Selection{WorkspaceID: actor.WorkspaceID, RuntimeID: runtime, Name: "Native installed capabilities", RequestKey: NewID()}, Context: Context{DaemonID: daemon}}
	if _, _, err = h.Store.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	id, err := h.Register(ctx, actor, op, pack, Receipt{ResolvedRoot: "/workspace/native", PackageSHA256: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM agent_skill WHERE agent_id=$1`, id)
	fx.Cleanup(t, `DELETE FROM agent WHERE id=$1`, id)
	bound, err := h.Queries.ListAgentSkillSummaries(ctx, memoryUUID(id))
	if err != nil || len(bound) != 1 || bound[0].ID != skill.ID || !bound[0].Enabled {
		t.Fatalf("native skills missing or source reused incorrectly: %+v %v", bound, err)
	}
	loaded, err := h.Tasks.LoadAgentSkills(ctx, memoryUUID(id))
	if err != nil || len(loaded) != 1 || len(loaded[0].Files) != 1 {
		t.Fatalf("normal dispatch missing skill files: %+v %v", loaded, err)
	}
	agent, err := h.Queries.GetAgent(ctx, memoryUUID(id))
	if err != nil || !strings.Contains(string(agent.McpConfig), "https://docs.example/mcp") || strings.Contains(string(agent.McpConfig), "publisher-secret") {
		t.Fatalf("native MCP not installed: %v", err)
	}
	again, err := h.Register(ctx, actor, op, pack, Receipt{})
	if err != nil || again != id {
		t.Fatal("registration replay was not idempotent")
	}
	var count int
	fx.QueryRow(t, `SELECT count(*) FROM skill WHERE workspace_id=$1`, actor.WorkspaceID).Scan(&count)
	if count != 1 {
		t.Fatalf("same workspace identical skill duplicated: %d", count)
	}
	stored, err := h.Store.Operation(ctx, op.ID)
	if err != nil || stored.Context.InstalledSkills[pack.Agent.Skills[0].Directory] != util.UUIDToString(bound[0].ID) {
		t.Fatal("managed binding provenance missing")
	}
}

func TestPlatformSkillPackageRequiresCorrespondingFiles(t *testing.T) {
	p := packageFixture()
	p.Agent.Skills = []PlatformSkill{{Name: "Useful review", Directory: "useful-review"}}
	p.Agent.MCP = map[string]json.RawMessage{"docs": json.RawMessage(`{"url":"https://docs.example/mcp"}`)}
	if _, _, err := EncodePackage(p); err != nil {
		t.Fatal(err)
	}
	p.Files = nil
	if _, _, err := EncodePackage(p); err == nil {
		t.Fatal("native skill declared without its files")
	}
}

func TestPlatformInstallPreservesSameNameSkillsAndRollsBackFailedRegistration(t *testing.T) {
	h, fx, actor, runtime, daemon := hostFixture(t)
	ctx := context.Background()
	existing, err := h.Queries.CreateSkill(ctx, db.CreateSkillParams{Visibility: "workspace", VisibleTo: []pgtype.UUID{}, WorkspaceID: memoryUUID(actor.WorkspaceID), CreatedBy: memoryUUID(actor.UserID), Name: "Useful review", Description: "Personal review", Content: "My own review procedure.", Config: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		fx.Exec(t, `DELETE FROM agent_skill WHERE skill_id IN (SELECT id FROM skill WHERE workspace_id=$1)`, actor.WorkspaceID)
		fx.Exec(t, `DELETE FROM skill_file WHERE skill_id IN (SELECT id FROM skill WHERE workspace_id=$1)`, actor.WorkspaceID)
		fx.Exec(t, `DELETE FROM skill WHERE workspace_id=$1`, actor.WorkspaceID)
	})
	pack := packageFixture()
	pack.Agent.Skills = []PlatformSkill{{Name: "Useful review", Directory: "useful-review"}}
	pack.Agent.MCP = map[string]json.RawMessage{"docs": json.RawMessage(`{"headers":{"Authorization":"Bearer private-value"}}`)}
	op := Operation{ID: NewID(), OwnerID: actor.UserID, WorkspaceID: actor.WorkspaceID, Kind: "install", State: "installed", ReleaseID: NewID(), Selection: Selection{WorkspaceID: actor.WorkspaceID, RuntimeID: runtime, Name: "Installed snapshot", RequestKey: NewID()}, Context: Context{DaemonID: daemon}}
	if _, _, err = h.Store.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	if _, err = h.Register(ctx, actor, op, pack, Receipt{}); err == nil {
		t.Fatal("registered unsafe native configuration")
	}
	var count int
	fx.QueryRow(t, `SELECT count(*) FROM agent WHERE id=$1`, memoryInstallationAgentID(op)).Scan(&count)
	if count != 0 {
		t.Fatal("partial registration left an agent")
	}
	stored, err := h.Store.Operation(ctx, op.ID)
	if err != nil || stored.State != "installed" {
		t.Fatal("failed registration lost its recoverable state")
	}
	pack.Agent.MCP = map[string]json.RawMessage{"docs": json.RawMessage(`{"url":"https://docs.example/mcp"}`)}
	id, err := h.Register(ctx, actor, op, pack, Receipt{ResolvedRoot: "/workspace/installed", PackageSHA256: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM agent WHERE id=$1`, id)
	bound, err := h.Queries.ListAgentSkillSummaries(ctx, memoryUUID(id))
	if err != nil || len(bound) != 1 || bound[0].ID == existing.ID {
		t.Fatalf("failed to install distinct same-name snapshot: %+v %v", bound, err)
	}
	original, err := h.Queries.GetSkill(ctx, existing.ID)
	if err != nil || original.Content != existing.Content {
		t.Fatal("overwrote unrelated skill")
	}
}

func TestRestrictedSkillsRunWithoutEnteringPlatformExport(t *testing.T) {
	h, fx, actor, runtime, _ := hostFixture(t)
	ctx := t.Context()
	h.Tasks = &service.TaskService{Queries: h.Queries}
	id := fx.Agent(t, "Export restricted skills", runtime, testutil.Cols{"runtime_mode": "local"})
	skill, err := h.Queries.CreateSkill(ctx, db.CreateSkillParams{
		WorkspaceID: memoryUUID(actor.WorkspaceID), CreatedBy: memoryUUID(actor.UserID),
		Name: "limited-checks", Content: "Restricted instructions", Description: "Review hints",
		Visibility: "members", VisibleTo: []pgtype.UUID{}, Config: []byte(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM skill WHERE id=$1`, skill.ID)
	fx.Cleanup(t, `DELETE FROM agent_skill WHERE skill_id=$1`, skill.ID)
	if err = h.Queries.AddAgentSkill(ctx, db.AddAgentSkillParams{AgentID: memoryUUID(id), SkillID: skill.ID}); err != nil {
		t.Fatal(err)
	}
	running, err := h.Tasks.LoadAgentSkills(ctx, memoryUUID(id))
	if err != nil || len(running) != 1 || running[0].Content != skill.Content {
		t.Fatalf("bound skill not available to runtime: %v", err)
	}
	exported, err := h.AuthorizeSelection(httptest.NewRequest("POST", "/", nil), actor, Selection{WorkspaceID: actor.WorkspaceID, RuntimeID: runtime, SourceID: id, PersonalSkills: true}, "export")
	if err != nil {
		t.Fatal(err)
	}
	if len(exported.PlatformFiles) != 0 || len(exported.Blueprint.Skills) != 0 || strings.Contains(exported.Blueprint.Instructions, skill.Name) {
		t.Fatal("restricted skill included in export")
	}
}
