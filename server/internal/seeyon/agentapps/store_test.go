package agentapps

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

func databaseFixture(t *testing.T) (*Store, *dbfx.Fixture, string) {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL is required for database-backed tests")
	}
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := dbfx.New(pool, "", "")
	user := f.User(t, "Agent Apps Test", "agentapps-"+uuid.NewString()+"@example.test")
	workspace := f.Workspace(t, "Agent Apps Test", "agentapps-"+uuid.NewString())
	f = dbfx.New(pool, workspace, user)
	agent := f.Agent(t, "Figma Agent", "")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM seeyon_agent_app_binding WHERE workspace_id=$1", workspace)
	})
	return &Store{Pool: pool}, f, agent
}

func TestStoreRoundTripCASAndWorkspaceScope(t *testing.T) {
	s, f, agent := databaseFixture(t)
	ctx := context.Background()
	binding := Binding{WorkspaceID: f.WorkspaceID, AgentID: agent, AppID: "figma", Enabled: true, SelectedAccountID: "account-a", EnabledTools: []string{}, Accounts: []Account{{AuthorizationProvider: "claude", GrantID: "grant-a", ID: "account-a", Label: "design", RuntimeID: uuid.NewString(), DaemonID: uuid.NewString(), Provider: "pi", Status: "connected", ConnectedAt: time.Now(), Tools: []Tool{{Name: "whoami", InputSchema: json.RawMessage(`{"type":"object"}`)}}}}}
	if err := s.Save(ctx, binding, 0); err != nil {
		t.Fatal(err)
	}
	rows, err := s.List(ctx, f.WorkspaceID, agent)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	if rows[0].Accounts[0].AuthorizationProvider != "claude" || rows[0].Accounts[0].Provider != "pi" || rows[0].Accounts[0].RuntimeID != binding.Accounts[0].RuntimeID || rows[0].Accounts[0].GrantID != "grant-a" || rows[0].Revision != 1 || len(rows[0].Accounts[0].Tools) != 1 || rows[0].EnabledTools == nil {
		t.Fatal("round-trip lost tool grants or revision")
	}
	rows, err = s.List(ctx, uuid.NewString(), agent)
	if err != nil || len(rows) != 0 {
		t.Fatal("workspace filtering failed")
	}
	if err = s.Save(ctx, binding, 0); err == nil {
		t.Fatal("duplicate insert overwrote binding")
	}
	if err = s.Save(ctx, binding, 1); err != nil {
		t.Fatal(err)
	}
	if err = s.Save(ctx, binding, 1); err == nil {
		t.Fatal("stale revision overwrote binding")
	}
	rows, _ = s.List(ctx, f.WorkspaceID, agent)
	if rows[0].Revision != 2 {
		t.Fatal("revision did not advance")
	}
}

func TestStoreRejectsDeletedAndArchivedAgents(t *testing.T) {
	s, f, agent := databaseFixture(t)
	ctx := context.Background()
	missing := Binding{WorkspaceID: f.WorkspaceID, AgentID: uuid.NewString(), AppID: "figma"}
	if err := s.Save(ctx, missing, 0); err == nil {
		t.Fatal("inserted binding for missing agent")
	}
	f.Exec(t, "UPDATE agent SET archived_at=now() WHERE id=$1", agent)
	archived := Binding{WorkspaceID: f.WorkspaceID, AgentID: agent, AppID: "figma"}
	if err := s.Save(ctx, archived, 0); err == nil {
		t.Fatal("inserted binding for archived agent")
	}
	if n := f.Count(t, "SELECT count(*) FROM seeyon_agent_app_binding WHERE workspace_id=$1", f.WorkspaceID); n != 0 {
		t.Fatalf("orphan rows=%d", n)
	}
}

func TestStoreSaveWaitsForAgentDeletionAndDoesNotLeaveOrphan(t *testing.T) {
	s, f, agent := databaseFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT id FROM agent WHERE id=$1 FOR UPDATE", agent); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Save(ctx, Binding{WorkspaceID: f.WorkspaceID, AgentID: agent, AppID: "figma"}, 0) }()
	select {
	case err := <-done:
		t.Fatalf("save passed deletion fence before lock released: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if _, err = tx.Exec(ctx, "DELETE FROM agent WHERE id=$1", agent); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err == nil {
		t.Fatal("save inserted binding after agent deletion")
	}
	if n := f.Count(t, "SELECT count(*) FROM seeyon_agent_app_binding WHERE workspace_id=$1", f.WorkspaceID); n != 0 {
		t.Fatalf("orphan rows=%d", n)
	}
}
