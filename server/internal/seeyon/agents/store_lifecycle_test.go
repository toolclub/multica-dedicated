package agents

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Wait for PostgreSQL to confirm the dependency rather than assuming scheduler timing.
func waitPlazaBlockedBy(t *testing.T, s *Store, blocker uint32, queryName string) int32 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var pid int32
		err := s.Pool.QueryRow(ctx, `SELECT pid FROM pg_stat_activity WHERE $1::integer = ANY(pg_blocking_pids(pid)) AND query LIKE '%' || $2::text || '%' LIMIT 1`, blocker, queryName).Scan(&pid)
		if err == nil {
			return pid
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("expected database lock dependency was not observed")
		case <-tick.C:
		}
	}
}

func assertPlazaWorkspaceEmpty(t *testing.T, s *Store, workspace string) {
	t.Helper()
	var count int
	err := s.Pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM seeyon_agent_listing WHERE source_workspace_id=$1) + (SELECT count(*) FROM seeyon_agent_operation WHERE workspace_id=$1)`, workspace).Scan(&count)
	if err != nil || count != 0 {
		t.Fatalf("workspace retained Plaza rows: %d %v", count, err)
	}
}

func TestWorkspaceDeletionWaitsForPublicationAndDeletesItsRelease(t *testing.T) {
	for _, update := range []bool{false, true} {
		name := "new-listing"
		if update {
			name = "new-version"
		}
		t.Run(name, func(t *testing.T) { testWorkspaceDeletionWaitsForPublication(t, update) })
	}
}
func testWorkspaceDeletionWaitsForPublication(t *testing.T, update bool) {
	s, fx := plazaStoreFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	op := storeOperation(t, s, fx, "awaiting_review")
	if update {
		if _, err := s.Publish(ctx, op, packageFixture()); err != nil {
			t.Fatal(err)
		}
		prior, err := s.Operation(ctx, op.ID)
		if err != nil {
			t.Fatal(err)
		}
		op = storeOperation(t, s, fx, "awaiting_review")
		op.Selection.ListingID = prior.Selection.ListingID
		op.Selection.Name = prior.Selection.Name
	}
	// Pause Publish only after it has acquired its workspace KEY SHARE lock.
	blocker, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	if _, err = db.New(blocker).SeeyonPlazaStoreLockPublication(ctx, db.SeeyonPlazaStoreLockPublicationParams{ID: op.ID, OwnerID: op.OwnerID, WorkspaceID: op.WorkspaceID}); err != nil {
		t.Fatal(err)
	}
	type published struct {
		release string
		err     error
	}
	result := make(chan published, 1)
	go func() { id, e := s.Publish(ctx, op, packageFixture()); result <- published{id, e} }()
	publisherPID := waitPlazaBlockedBy(t, s, blocker.Conn().PgConn().PID(), "SeeyonPlazaStoreLockPublication")
	deleted := make(chan error, 1)
	go func() {
		tx, e := s.Pool.Begin(ctx)
		if e != nil {
			deleted <- e
			return
		}
		defer tx.Rollback(context.Background())
		e = CleanupWorkspace(ctx, tx, fx.WorkspaceID)
		if e == nil {
			_, e = tx.Exec(ctx, `DELETE FROM workspace WHERE id=$1`, fx.WorkspaceID)
		}
		if e == nil {
			e = tx.Commit(ctx)
		}
		deleted <- e
	}()
	waitPlazaBlockedBy(t, s, uint32(publisherPID), "SeeyonPlazaStoreLockWorkspaceForCleanup")
	if err = blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	publication := <-result
	if publication.err != nil {
		t.Fatal(publication.err)
	}
	if err = <-deleted; err != nil {
		t.Fatal(err)
	}
	assertPlazaWorkspaceEmpty(t, s, fx.WorkspaceID)
	var count int
	if err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_release WHERE id=$1`, publication.release).Scan(&count); err != nil || count != 0 {
		t.Fatalf("concurrent release survived deletion: %d %v", count, err)
	}
}

func TestPublicationWaitingForDeletedWorkspaceCannotCreateOrphan(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	op := storeOperation(t, s, fx, "awaiting_review")
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	// Use the same entry lock as the real workspace handler, not a test-only lock.
	workspaceID, err := parseID(fx.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.New(tx).LockWorkspaceForDelete(ctx, workspaceID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, e := s.Publish(ctx, op, packageFixture()); result <- e }()
	waitPlazaBlockedBy(t, s, tx.Conn().PgConn().PID(), "SeeyonPlazaStoreLockWorkspaceForPublish")
	// Another workspace can publish while this deletion remains blocked/open.
	other, otherFX := plazaStoreFixture(t)
	otherOp := storeOperation(t, other, otherFX, "awaiting_review")
	if _, err = other.Publish(ctx, otherOp, packageFixture()); err != nil {
		t.Fatalf("unrelated workspace publication blocked: %v", err)
	}
	if err = CleanupWorkspace(ctx, tx, fx.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM workspace WHERE id=$1`, fx.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var api *APIError
	if err = <-result; !errors.As(err, &api) || api.Status != 404 {
		t.Fatalf("late publication did not reject deleted workspace: %v", err)
	}
	assertPlazaWorkspaceEmpty(t, s, fx.WorkspaceID)
}

func TestWorkspaceDeletionRemovesFileOperationsAndFencesEnqueue(t *testing.T) {
	service, _, actor, agent, runtime := workspaceFileFixture(t)
	store := service.Store.(*Store)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	queued := workspaceFileInput{AgentID: agent, RequestID: NewID(), Path: "AGENTS.md", Action: "read"}
	fileCall(t, service, actor, "POST", "/workspace-files", queued, 202, nil)
	binding, err := store.Binding(ctx, agent)
	if err != nil || binding == nil {
		t.Fatalf("resolve test installation binding: %v", err)
	}
	tx, err := store.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	workspaceID, err := parseID(actor.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.New(tx).LockWorkspaceForDelete(ctx, workspaceID); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() {
		_, err := db.New(store.Pool).SeeyonWorkspaceFileCreate(ctx, db.SeeyonWorkspaceFileCreateParams{
			ID: NewID(), OwnerID: actor.UserID, WorkspaceID: actor.WorkspaceID,
			AgentID: agent, RuntimeID: runtime, DaemonID: binding.DaemonID, Data: []byte(`{}`),
		})
		result <- err
	}()
	waitPlazaBlockedBy(t, store, tx.Conn().PgConn().PID(), "SeeyonWorkspaceFileCreate")
	if err = CleanupWorkspace(ctx, tx, actor.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM workspace WHERE id=$1`, actor.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-result; !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("late file operation did not reject deleted workspace: %v", err)
	}
	var count int
	if err = store.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_workspace_file_operation WHERE workspace_id=$1`, actor.WorkspaceID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("workspace retained file operations: %d %v", count, err)
	}
}
