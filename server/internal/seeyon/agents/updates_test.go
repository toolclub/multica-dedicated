package agents

import (
	"context"
	"encoding/json"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCapabilityUpdatePreservesAgentIdentityAndRejectsPersonalEdits(t *testing.T) {
	h, fx, a, rt, daemon := hostFixture(t)
	ctx := context.Background()
	pack := packageFixture()
	pack.Agent.Skills = []PlatformSkill{{Name: "Useful review", Directory: "useful-review"}}
	pack.Agent.MCP = map[string]json.RawMessage{"docs": json.RawMessage(`{"url":"https://docs.example/v1"}`)}
	t.Cleanup(func() {
		fx.Exec(t, `DELETE FROM agent_skill WHERE skill_id IN (SELECT id FROM skill WHERE workspace_id=$1)`, a.WorkspaceID)
		fx.Exec(t, `DELETE FROM skill_file WHERE skill_id IN (SELECT id FROM skill WHERE workspace_id=$1)`, a.WorkspaceID)
		fx.Exec(t, `DELETE FROM skill WHERE workspace_id=$1`, a.WorkspaceID)
	})
	pub := Operation{ID: NewID(), OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, State: "awaiting_review", Kind: "export", Selection: Selection{WorkspaceID: a.WorkspaceID, Name: "Update fixture " + NewID(), RequestKey: NewID(), SourceID: NewID()}, Context: Context{OwnerName: "Example"}}
	if _, _, err := h.Store.CreateOperation(ctx, pub); err != nil {
		t.Fatal(err)
	}
	release, err := h.Store.Publish(ctx, pub, pack)
	if err != nil {
		t.Fatal(err)
	}
	pub, err = h.Store.Operation(ctx, pub.ID)
	if err != nil {
		t.Fatal(err)
	}
	listing := pub.Selection.ListingID
	fx.Cleanup(t, `DELETE FROM seeyon_agent_listing WHERE id=$1`, listing)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_release WHERE listing_id=$1`, listing)
	op := Operation{ID: NewID(), OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, Kind: "install", State: "installed", ReleaseID: release, Selection: Selection{WorkspaceID: a.WorkspaceID, RuntimeID: rt, Root: "/workspace/update", Name: "Local expert", RequestKey: NewID(), ListingID: listing}, Context: Context{DaemonID: daemon, Provider: "codex"}}
	op.Selection.ProjectID = fx.Project(t, "Recipient default project")
	if _, _, err = h.Store.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	receipt := Receipt{ResolvedRoot: op.Selection.Root, PackageSHA256: "fixture"}
	id, err := h.Register(ctx, a, op, pack, receipt)
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM agent WHERE id=$1`, id)
	initialSkills, err := h.Queries.ListAgentSkillSummaries(ctx, memoryUUID(id))
	if err != nil || len(initialSkills) != 1 {
		t.Fatalf("native installation skills: %v %+v", err, initialSkills)
	}
	if _, err = h.Queries.SetAgentSkillEnabled(ctx, db.SetAgentSkillEnabledParams{AgentID: memoryUUID(id), SkillID: initialSkills[0].ID, Enabled: false}); err != nil {
		t.Fatal(err)
	}
	op, err = h.Store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	selection := op.Selection
	selection.TargetAgentID = id
	selection.InstallMode = "existing"
	if _, err = h.authorizeUpdate(ctx, a, selection); err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE agent SET name='Recipient name',model='recipient-model',custom_env='{"PERSONAL_SETTING":"preserved"}'::jsonb WHERE id=$1`, id)
	pack.Agent.Description = "Improved capability"
	pack.Agent.MCP["docs"] = json.RawMessage(`{"url":"https://docs.example/v2"}`)
	pack.Files[0].Content += "\nVerify the updated contract.\n"
	pack.Files[0].SHA256 = Digest([]byte(pack.Files[0].Content))
	nextPub := pub
	nextPub.ID = NewID()
	nextPub.State = "awaiting_review"
	nextPub.Selection.RequestKey = NewID()
	if _, _, err = h.Store.CreateOperation(ctx, nextPub); err != nil {
		t.Fatal(err)
	}
	nextRelease, err := h.Store.Publish(ctx, nextPub, pack)
	if err != nil {
		t.Fatal(err)
	}
	next := op
	next.ID = NewID()
	next.AgentID = ""
	next.State = "installed"
	next.ReleaseID = nextRelease
	next.Selection = selection
	next.Selection.RequestKey = NewID()
	next.Selection.ProjectID = ""
	next.Context.PreviousOperationID = op.ID
	next.Context.PreviousReleaseID = release
	if _, _, err = h.Store.CreateOperation(ctx, next); err != nil {
		t.Fatal(err)
	}
	updated, err := h.Register(ctx, a, next, pack, receipt)
	if err != nil || updated != id {
		t.Fatalf("update registered wrong agent: %v", err)
	}
	updatedSkills, err := h.Queries.ListAgentSkillSummaries(ctx, memoryUUID(id))
	if err != nil || len(updatedSkills) != 1 || updatedSkills[0].Enabled || updatedSkills[0].ID == initialSkills[0].ID {
		t.Fatalf("native update did not preserve disabled binding with new content: %v %+v", err, updatedSkills)
	}
	current, err := h.Queries.GetAgent(ctx, memoryUUID(id))
	if err != nil || !jsonEqual(current.McpConfig, []byte(`{"mcpServers":{"docs":{"url":"https://docs.example/v2"}}}`)) {
		t.Fatalf("native MCP update failed: %v", err)
	}
	var desc, name, model string
	var env []byte
	fx.QueryRow(t, `SELECT description,custom_env,name,model FROM agent WHERE id=$1`, id).Scan(&desc, &env, &name, &model)
	var vars map[string]string
	_ = json.Unmarshal(env, &vars)
	if desc != pack.Agent.Description || vars["PERSONAL_SETTING"] != "preserved" {
		t.Fatal("update lost recipient configuration")
	}
	if name != "Recipient name" || model != "recipient-model" {
		t.Fatal("update replaced daily name/model")
	}
	binding, err := h.Store.Binding(ctx, id)
	if err != nil || binding.ProjectID != op.Selection.ProjectID {
		t.Fatalf("default project lost: %v", err)
	}
	if _, err = h.authorizeUpdate(ctx, a, selection); err != nil {
		t.Fatal(err)
	}
	third := next
	third.ID = NewID()
	third.Context.PreviousOperationID = next.ID
	third.Context.PreviousReleaseID = nextRelease
	third.Selection.RequestKey = NewID()
	if _, _, err = h.Store.CreateOperation(ctx, third); err != nil {
		t.Fatal(err)
	}
	newRuntime := fx.Runtime(t, "Rebound runtime")
	fx.Exec(t, `UPDATE agent SET runtime_id=$2 WHERE id=$1`, id, newRuntime)
	if _, err = h.Register(ctx, a, third, pack, receipt); err == nil {
		t.Fatal("runtime rebound during installation accepted")
	}
	fx.Exec(t, `UPDATE agent SET runtime_id=$2 WHERE id=$1`, id, rt)
	fx.Exec(t, `UPDATE agent SET instructions='My personal workflow' WHERE id=$1`, id)
	if _, err = h.authorizeUpdate(ctx, a, selection); err == nil {
		t.Fatal("custom role overwritten by update")
	}
	if _, err = h.Register(ctx, Actor{UserID: NewID()}, next, pack, receipt); err == nil {
		t.Fatal("other owner updated installation")
	}
}

func TestRegistrationRejectsStaleAttempt(t *testing.T) {
	h, _, a, rt, daemon := hostFixture(t)
	ctx := context.Background()
	op := Operation{ID: NewID(), OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, Kind: "install", State: "installed", Attempt: 2, Selection: Selection{WorkspaceID: a.WorkspaceID, RuntimeID: rt, Name: "attempt", RequestKey: NewID()}, Context: Context{DaemonID: daemon}, ReleaseID: NewID()}
	if _, _, err := h.Store.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	old := op
	old.Attempt = 1
	if _, err := h.Register(ctx, a, old, Package{}, Receipt{}); err == nil {
		t.Fatal("stale worker registered current installation")
	}
}
