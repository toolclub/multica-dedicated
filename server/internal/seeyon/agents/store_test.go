package agents

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestStoreOperationRequestKeyPreservesTextCase(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	lower := "aabbccdd-1122-4333-8444-aabbccddeeff"
	upper := strings.ToUpper(lower)
	createdIDs := map[string]string{}
	for _, key := range []string{lower, lower, upper, upper} {
		selection := selectionFixture()
		selection.WorkspaceID = fx.WorkspaceID
		selection.RequestKey = key
		op := Operation{ID: NewID(), OwnerID: fx.UserID, WorkspaceID: fx.WorkspaceID,
			Kind: "export", State: "pending", Attempt: 1, Selection: selection}
		saved, fresh, err := s.CreateOperation(ctx, op)
		if err != nil {
			t.Fatal(err)
		}
		if previous, exists := createdIDs[key]; exists {
			if fresh || saved.ID != previous {
				t.Fatalf("same text key was not idempotent: fresh=%t id=%s want=%s", fresh, saved.ID, previous)
			}
		} else {
			if !fresh || saved.ID != op.ID {
				t.Fatalf("different text key was normalized into another operation: key=%s fresh=%t", key, fresh)
			}
			createdIDs[key] = saved.ID
		}
		if saved.Selection.RequestKey != key {
			t.Fatalf("request key text changed: got %q want %q", saved.Selection.RequestKey, key)
		}
	}
	if createdIDs[lower] == createdIDs[upper] {
		t.Fatal("case-distinct UUID text keys shared an operation")
	}
	items, err := s.Operations(ctx, Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID})
	if err != nil || len(items) != 2 {
		t.Fatalf("expected exactly two case-distinct operations: count=%d error=%v", len(items), err)
	}
}

func plazaStoreFixture(t *testing.T) (*Store, *testutil.Fixture) {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL absent; use the managed make env-exec environment")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err = pool.Ping(context.Background()); err != nil {
		t.Fatalf("managed database unavailable: %v", err)
	}
	fx := testutil.New(pool, "", NewID())
	fx.WorkspaceID = fx.Workspace(t, "Plaza store test", "plaza-store-"+NewID())
	fx.Cleanup(t, `DELETE FROM seeyon_agent_listing WHERE owner_id=$1`, fx.UserID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_release WHERE listing_id IN (SELECT id FROM seeyon_agent_listing WHERE owner_id=$1)`, fx.UserID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_operation WHERE owner_id=$1`, fx.UserID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_event WHERE workspace_id=$1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, fx.WorkspaceID)
	return &Store{Pool: pool}, fx
}
func storeOperation(t *testing.T, s *Store, fx *testutil.Fixture, state string) Operation {
	t.Helper()
	sel := selectionFixture()
	sel.WorkspaceID = fx.WorkspaceID
	sel.SourceID = NewID()
	sel.Name = "Fixture " + NewID()
	op := Operation{ID: NewID(), OwnerID: fx.UserID, WorkspaceID: fx.WorkspaceID, Kind: "export", State: state, Selection: sel, Context: Context{OwnerName: "Fixture Owner", Provider: "codex"}, Attempt: 1}
	saved, fresh, err := s.CreateOperation(context.Background(), op)
	if err != nil || !fresh {
		t.Fatalf("create: %t %v", fresh, err)
	}
	return saved
}
func TestStoreOperationIdempotencyAndCAS(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, s, fx, "pending")
	other := op
	other.ID = NewID()
	saved, fresh, err := s.CreateOperation(ctx, other)
	if err != nil || fresh || saved.ID != op.ID {
		t.Fatalf("idempotency: %t %+v %v", fresh, saved, err)
	}
	op.State = "running"
	if err = s.UpdateOperation(ctx, op, "pending"); err != nil {
		t.Fatal(err)
	}
	op.State = "failed"
	if err = s.UpdateOperation(ctx, op, "pending"); err == nil {
		t.Fatal("stale update accepted")
	}
	if err = s.AttachTask(ctx, op.ID, NewID(), op.Attempt); err != nil {
		t.Fatal(err)
	}
	if err = s.AttachTask(ctx, op.ID, NewID(), op.Attempt); err == nil {
		t.Fatal("conflicting task rebound")
	}
	items, err := s.Operations(ctx, Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID})
	if err != nil || len(items) != 1 {
		t.Fatalf("owner list %v %v", items, err)
	}
	others, err := s.Operations(ctx, Actor{UserID: NewID(), WorkspaceID: fx.WorkspaceID})
	if err != nil || len(others) != 0 {
		t.Fatal("operation leaked between owners")
	}
}
func TestStorePublicationNamesVersionsAndWithdrawal(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, s, fx, "awaiting_review")
	p := packageFixture()
	release, err := s.Publish(ctx, op, p)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.Operation(ctx, op.ID)
	if err != nil || saved.State != "published" || saved.Selection.ListingID == "" {
		t.Fatalf("publish state: %+v %v", saved, err)
	}
	again, err := s.Publish(ctx, op, p)
	if err != nil || again != release {
		t.Fatal("publication replay created another version")
	}
	b, sha, rid, err := s.Release(ctx, fx.WorkspaceID, saved.Selection.ListingID, "")
	if err != nil || Digest(b) != sha || rid != release {
		t.Fatalf("release %v", err)
	}
	listings, err := s.List(ctx, Actor{UserID: NewID(), WorkspaceID: fx.WorkspaceID}, CatalogFilter{Search: op.Selection.Name})
	if err != nil || len(listings) != 1 || listings[0].CanManage {
		t.Fatalf("instance visibility %+v %v", listings, err)
	}
	second := storeOperation(t, s, fx, "awaiting_review")
	second.Selection.ListingID = saved.Selection.ListingID
	second.Selection.Name = op.Selection.Name
	secondRelease, err := s.Publish(ctx, second, p)
	if err != nil || secondRelease == release {
		t.Fatalf("new version %v", err)
	}
	oldBytes, _, _, err := s.Release(ctx, fx.WorkspaceID, saved.Selection.ListingID, release)
	if err != nil || string(oldBytes) != string(b) {
		t.Fatal("immutable release changed")
	}
	collision := storeOperation(t, s, fx, "awaiting_review")
	collision.Selection.Name = "  " + op.Selection.Name + "  "
	_, err = s.Publish(ctx, collision, p)
	var api *APIError
	if !errors.As(err, &api) || api.Status != 409 {
		t.Fatalf("name collision %v", err)
	}
	if err = s.Withdraw(ctx, saved.Selection.ListingID, Actor{UserID: NewID(), WorkspaceID: fx.WorkspaceID}); err == nil {
		t.Fatal("non-owner withdrew listing")
	}
	if err = s.Withdraw(ctx, saved.Selection.ListingID, Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = s.Release(ctx, fx.WorkspaceID, saved.Selection.ListingID, ""); err == nil {
		t.Fatal("withdrawn release available for new install")
	}
	if _, _, _, err = s.Release(ctx, fx.WorkspaceID, saved.Selection.ListingID, release); err != nil {
		t.Fatal("pinned in-progress installation lost its release")
	}
}
func TestStoreTransientSecretsClearOnTerminalOrExpiry(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, s, fx, "pending")
	if err := s.StoreSecret(ctx, op.ID, op.Attempt, []byte("ciphertext")); err != nil {
		t.Fatal(err)
	}
	raw, err := s.LoadSecret(ctx, op.ID, op.Attempt)
	if err != nil || string(raw) != "ciphertext" {
		t.Fatalf("secret %v", err)
	}
	fx.Exec(t, `UPDATE seeyon_agent_operation SET secret_expires_at=now()-interval '1 second' WHERE id=$1`, op.ID)
	raw, err = s.LoadSecret(ctx, op.ID, op.Attempt)
	if err != nil || len(raw) != 0 {
		t.Fatal("expired ciphertext retained")
	}
	if err = s.StoreSecret(ctx, op.ID, op.Attempt, []byte("ciphertext")); err != nil {
		t.Fatal(err)
	}
	op.State = "failed"
	if err = s.UpdateOperation(ctx, op, "pending"); err != nil {
		t.Fatal(err)
	}
	var count int
	fx.QueryRow(t, `SELECT count(*) FROM seeyon_agent_operation WHERE id=$1 AND secret_ciphertext IS NOT NULL`, op.ID).Scan(&count)
	if count != 0 {
		t.Fatal("terminal operation retained secret")
	}
}

func TestStoreRejectsOldCallbackAfterRetryGeneration(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	old := storeOperation(t, s, fx, "running")
	old.TaskID = NewID()
	old.SessionID = NewID()
	if err := s.UpdateOperation(ctx, old, "running"); err != nil {
		t.Fatal(err)
	}
	failed := old
	failed.State = "failed"
	if err := s.UpdateOperation(ctx, failed, "running"); err != nil {
		t.Fatal(err)
	}
	retry := failed
	retry.State = "pending"
	retry.Attempt++
	retry.TaskID = ""
	retry.SessionID = NewID()
	if err := s.UpdateOperation(ctx, retry, "failed"); err != nil {
		t.Fatal(err)
	}
	old.State = "installed"
	if err := s.UpdateOperation(ctx, old, "pending", "running"); err == nil {
		t.Fatal("old authenticated callback overwrote retried generation")
	}
	if err := s.AttachTask(ctx, retry.ID, NewID(), old.Attempt); err == nil {
		t.Fatal("old dispatch attached task to retry")
	}
	latest, err := s.Operation(ctx, old.ID)
	if err != nil || latest.Attempt != retry.Attempt || latest.State != "pending" {
		t.Fatalf("retry corrupted %+v %v", latest, err)
	}
}

func TestSecretCallbacksCannotCrossRetryGenerations(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	old := storeOperation(t, s, fx, "running")
	if err := s.StoreSecret(ctx, old.ID, old.Attempt, []byte("attempt-one-ciphertext")); err != nil {
		t.Fatal(err)
	}
	// The prior callback already authenticated. Its database access is delayed
	// until a new generation and its replacement credential have been persisted.
	release := make(chan struct{})
	results := make(chan error, 3)
	go func() {
		<-release
		raw, err := s.LoadSecret(ctx, old.ID, old.Attempt)
		if err == nil || len(raw) != 0 {
			results <- errors.New("old callback read replacement credential")
			return
		}
		results <- nil
	}()
	go func() {
		<-release
		err := s.ClearSecret(ctx, old.ID, old.Attempt)
		if err == nil {
			results <- errors.New("old callback consumed replacement credential")
			return
		}
		results <- nil
	}()
	go func() {
		<-release
		err := s.StoreSecret(ctx, old.ID, old.Attempt, []byte("old-delayed-write"))
		if err == nil {
			results <- errors.New("old callback replaced retry credential")
			return
		}
		results <- nil
	}()
	failed := old
	failed.State = "failed"
	if err := s.UpdateOperation(ctx, failed, "running"); err != nil {
		t.Fatal(err)
	}
	retry := failed
	retry.State = "pending"
	retry.Attempt++
	if err := s.UpdateOperation(ctx, retry, "failed"); err != nil {
		t.Fatal(err)
	}
	if err := s.StoreSecret(ctx, retry.ID, retry.Attempt, []byte("attempt-two-ciphertext")); err != nil {
		t.Fatal(err)
	}
	close(release)
	for range 3 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	raw, err := s.LoadSecret(ctx, retry.ID, retry.Attempt)
	if err != nil || string(raw) != "attempt-two-ciphertext" {
		t.Fatalf("replacement credential changed: %v", err)
	}
	retry.State = "cancelled"
	if err = s.UpdateOperation(ctx, retry, "pending"); err != nil {
		t.Fatal(err)
	}
	if err = s.StoreSecret(ctx, retry.ID, retry.Attempt, []byte("late-write")); err == nil {
		t.Fatal("terminal generation accepted delayed credentials")
	}
}

func TestOperationListOmitsLargeSourceAndDraftButDetailRetainsThem(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, s, fx, "awaiting_review")
	draft := packageFixture()
	op.Draft = &draft
	op.Context.PlatformFiles = draft.Files
	op.Context.Blueprint = draft.Agent
	op.Receipt = []byte(`{"private":"receipt"}`)
	if err := s.UpdateOperation(ctx, op, "awaiting_review"); err != nil {
		t.Fatal(err)
	}
	items, err := s.Operations(ctx, Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID})
	if err != nil || len(items) != 1 {
		t.Fatalf("list %v", err)
	}
	summary := items[0]
	if summary.Draft != nil || summary.Receipt != nil || len(summary.Context.PlatformFiles) > 0 || summary.Context.Blueprint.Instructions != "" {
		t.Fatal("list returned source or preview bodies")
	}
	detail, err := s.Operation(ctx, op.ID)
	if err != nil || detail.Draft == nil || len(detail.Context.PlatformFiles) != 1 {
		t.Fatal("summary projection modified detail")
	}
}

func TestCleanupWorkspaceDeletesAllPublishedVersionsAndPreservesOtherWorkspace(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	other, otherFX := plazaStoreFixture(t)
	ctx := context.Background()
	publish := func(store *Store, fixture *testutil.Fixture) (Operation, string) {
		op := storeOperation(t, store, fixture, "awaiting_review")
		release, err := store.Publish(ctx, op, packageFixture())
		if err != nil {
			t.Fatal(err)
		}
		op, err = store.Operation(ctx, op.ID)
		if err != nil {
			t.Fatal(err)
		}
		return op, release
	}
	op, first := publish(s, fx)
	next := storeOperation(t, s, fx, "awaiting_review")
	next.Selection.ListingID = op.Selection.ListingID
	next.Selection.Name = op.Selection.Name
	second, err := s.Publish(ctx, next, packageFixture())
	if err != nil {
		t.Fatal(err)
	}
	otherOp, otherRelease := publish(other, otherFX)
	for _, fixture := range []*testutil.Fixture{fx, otherFX} {
		id := NewID()
		fixture.InsertNoID(t, "seeyon_agent_workspace_link", testutil.Cols{
			"agent_id": id, "workspace_id": fixture.WorkspaceID, "owner_id": fixture.UserID, "runtime_id": NewID(),
			"daemon_id": NewID(), "local_root": "/project", "generation": NewID(), "snapshot": `{"content":"owner rules"}`,
		}, "agent_id=$1", id)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = CleanupWorkspace(ctx, tx, fx.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_release WHERE id IN ($1,$2)`, first, second).Scan(&count); err != nil || count != 0 {
		t.Fatalf("release bytes retained: %d %v", count, err)
	}
	if err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_listing WHERE source_workspace_id=$1`, fx.WorkspaceID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("listing retained: %d %v", count, err)
	}
	for ws, want := range map[string]int{fx.WorkspaceID: 0, otherFX.WorkspaceID: 1} {
		if err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_workspace_link WHERE workspace_id=$1`, ws).Scan(&count); err != nil || count != want {
			t.Fatalf("workspace %s: got %d private workspace links, want %d: %v", ws, count, want, err)
		}
	}
	if _, _, _, err = other.Release(ctx, otherFX.WorkspaceID, otherOp.Selection.ListingID, otherRelease); err != nil {
		t.Fatalf("unrelated workspace changed: %v", err)
	}
}

func TestCompletionGuardPreventsObservationFromRejectingAdmittedReceipt(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, s, fx, "running")
	release, err := s.CompletionGuard(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// Another server observes a terminal task while completion validation is in flight.
	observer := &Store{Pool: s.Pool}
	failed := op
	failed.State, failed.ErrorCode = "failed", "execution_ended_without_receipt"
	got, err := observer.ReconcileOperation(ctx, failed)
	if err != nil || got.State != "running" {
		t.Fatalf("observer displaced in-flight completion: %s %v", got.State, err)
	}
	op.State, op.Stage = "awaiting_review", "complete"
	if err = s.UpdateOperation(ctx, op, "running"); err != nil {
		t.Fatal(err)
	}
	release()
	got, err = observer.ReconcileOperation(ctx, failed)
	if err != nil || got.State != "awaiting_review" {
		t.Fatalf("stale observation displaced receipt: %s %v", got.State, err)
	}
}

func TestCompletionGuardDoesNotReviveCancelledOrReconciledOperation(t *testing.T) {
	s, fx := plazaStoreFixture(t)
	ctx := context.Background()
	for _, terminal := range []string{"failed", "cancelled"} {
		op := storeOperation(t, s, fx, "running")
		release, err := s.CompletionGuard(ctx, op.ID)
		if err != nil {
			t.Fatal(err)
		}
		saved := op
		saved.State = terminal
		if err := s.UpdateOperation(ctx, saved, "running"); err != nil {
			release()
			t.Fatal(err)
		}
		op.State = "awaiting_review"
		err = s.UpdateOperation(ctx, op, "running")
		release()
		if err == nil {
			t.Fatalf("revived %s operation", terminal)
		}
	}
}
