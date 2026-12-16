package agents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func memorySyncFixture(t *testing.T) (*Service, *testutil.Fixture, Actor, string, string) {
	s, fx, a, agent, rt := workspaceFileFixture(t)
	op := Operation{ID: NewID(), OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, Kind: "install", State: "completed", Selection: Selection{RequestKey: NewID()}, Receipt: json.RawMessage(`{"bootstrap_files":{".agents/skills/workspace-compose/scripts/workspace-memory.mjs":"` + memoryLibraryReaderSHA256 + `"}}`)}
	if _, _, err := s.Store.CreateOperation(context.Background(), op); err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE seeyon_agent_installation SET operation_id=$2 WHERE agent_id=$1`, agent, op.ID)
	fx.Exec(t, `UPDATE agent_runtime SET metadata=$2 WHERE id=$1`, rt, `{"capabilities":["seeyon-workspace-files-v1","seeyon-agent-memory-v2","seeyon-agent-memory-sync-v1"]}`)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_event WHERE workspace_id=$1`, a.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, a.WorkspaceID)
	return s, fx, a, agent, rt
}

func TestMemorySyncRequiresInstalledLibraryReader(t *testing.T) {
	s, fx, a, agent, _ := memorySyncFixture(t)
	fx.Exec(t, `UPDATE seeyon_agent_operation SET data=jsonb_set(data, '{receipt}', '{"compose_version":"2026.11.30.1","bootstrap_files":{".agents/skills/workspace-compose/scripts/workspace-memory.mjs":"older-reader"}}') WHERE workspace_id=$1`, a.WorkspaceID)
	if state := syncState(t, s, a, agent); state.Supported || state.Status != "unsupported" || state.Reason != "workspace_compose_upgrade_required" {
		t.Fatalf("old reader reported compatible: %+v", state)
	}
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 409, nil)
}
func createSyncExperience(t *testing.T, s *Service, a Actor, agent, content string) Memory {
	t.Helper()
	var m Memory
	fileCall(t, s, a, "POST", "/memory", map[string]any{"agent_id": agent, "kind": "experience", "title": "Saved knowledge", "content": content, "load_mode": "always", "summary": "Use the saved knowledge"}, 201, &m)
	return m
}
func syncState(t *testing.T, s *Service, a Actor, agent string) memorySyncState {
	t.Helper()
	var state memorySyncState
	fileCall(t, s, a, "GET", "/memory/sync?agent_id="+agent+"&include_entries=true", nil, 200, &state)
	return state
}
func completeSync(t *testing.T, s *Service, id string) protocol.WorkspaceFileCommand {
	t.Helper()
	cmd, err := s.ClaimWorkspaceFile(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	result := &protocol.MemorySyncResult{Checksum: cmd.MemoryChecksum, IndexPath: cmd.Root + "/.agents/multica/memory/" + cmd.AgentID + "/library/runs/" + id + "/index.md", ConfirmedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if err = s.ReportWorkspaceFile(context.Background(), id, protocol.WorkspaceFileReport{ClaimToken: cmd.ClaimToken, MemorySync: result}); err != nil {
		t.Fatal(err)
	}
	return cmd
}
func TestMemorySyncReceiptDoesNotPretendConcurrentSaveWasDelivered(t *testing.T) {
	s, _, a, agent, _ := memorySyncFixture(t)
	m := createSyncExperience(t, s, a, agent, "old exact body\n")
	initial := syncState(t, s, a, agent)
	if initial.Status != "pending" || initial.DesiredChecksum == "" || initial.ConfirmedChecksum != "" {
		t.Fatalf("initial state: %+v", initial)
	}
	var op WorkspaceFileOperation
	input := memorySyncInput{AgentID: agent, RequestID: NewID()}
	fileCall(t, s, a, "POST", "/memory/sync", input, 202, &op)
	if got := syncState(t, s, a, agent); got.Status != "syncing" {
		t.Fatalf("pending command: %+v", got)
	}
	fileCall(t, s, a, "PATCH", "/memory/"+m.ID, map[string]any{"checksum": m.Checksum, "content": "new exact body\n"}, 200, &m)
	fileCall(t, s, a, "POST", "/memory/sync", input, 202, &op)
	old := completeSync(t, s, op.ID)
	if old.MemoryBundle.Entries[0].Content != "old exact body\n" {
		t.Fatal("idempotent retry changed frozen sync payload")
	}
	pending := syncState(t, s, a, agent)
	if pending.Status != "pending" || pending.DesiredChecksum == pending.ConfirmedChecksum || len(pending.Entries) != 1 || pending.Entries[0].Content != "old exact body\n" {
		t.Fatalf("save falsely marked synced: %+v", pending)
	}
	input.RequestID = NewID()
	fileCall(t, s, a, "POST", "/memory/sync", input, 202, &op)
	completeSync(t, s, op.ID)
	current := syncState(t, s, a, agent)
	if current.Status != "synced" || current.DesiredChecksum != current.ConfirmedChecksum || current.Entries[0].Content != "new exact body\n" {
		t.Fatalf("receipt not reflected: %+v", current)
	}
	fileCall(t, s, a, "PATCH", "/memory/"+m.ID, map[string]any{"checksum": m.Checksum, "status": "disabled"}, 200, &m)
	if got := syncState(t, s, a, agent); got.Status != "pending" || got.DesiredChecksum == current.DesiredChecksum {
		t.Fatal("disabling entry did not invalidate projection")
	}
}
func TestMemorySyncFailureExpiryCapabilityAndOwner(t *testing.T) {
	s, fx, a, agent, rt := memorySyncFixture(t)
	createSyncExperience(t, s, a, agent, "source")
	input := memorySyncInput{AgentID: agent, RequestID: NewID()}
	var op WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/memory/sync", input, 202, &op)
	cmd, err := s.ClaimWorkspaceFile(context.Background(), op.ID)
	if err != nil {
		t.Fatal(err)
	}
	bad := protocol.WorkspaceFileReport{ClaimToken: cmd.ClaimToken, MemorySync: &protocol.MemorySyncResult{Checksum: strings.Repeat("f", 64), IndexPath: "/wrong", ConfirmedAt: time.Now().UTC().Format(time.RFC3339Nano)}}
	if err = s.ReportWorkspaceFile(context.Background(), op.ID, bad); err == nil {
		t.Fatal("forged receipt accepted")
	}
	fx.Exec(t, `UPDATE seeyon_workspace_file_operation SET expires_at=now()-interval '1 second' WHERE id=$1`, op.ID)
	if state := syncState(t, s, a, agent); state.Status != "unconfirmed" || state.ConfirmedChecksum != "" {
		t.Fatalf("expiry: %+v", state)
	}
	if err = s.ReportWorkspaceFile(context.Background(), op.ID, protocol.WorkspaceFileReport{ClaimToken: cmd.ClaimToken, ErrorCode: "memory_sync_failed"}); err != nil {
		t.Fatal(err)
	}
	if state := syncState(t, s, a, agent); state.Status != "failed" {
		t.Fatalf("failure: %+v", state)
	}
	other := fx.User(t, "Other", "sync-other-"+NewID()+"@example.test")
	fx.Member(t, a.WorkspaceID, other, "admin")
	fileCall(t, s, Actor{UserID: other, WorkspaceID: a.WorkspaceID}, "GET", "/memory/sync?agent_id="+agent, nil, 404, nil)
	fx.Exec(t, `UPDATE agent_runtime SET metadata='{}',status='offline' WHERE id=$1`, rt)
	if state := syncState(t, s, a, agent); state.Status != "unsupported" || state.Supported {
		t.Fatalf("capability false success: %+v", state)
	}
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 409, nil)
}
func TestMemorySyncLibraryCapturesScopeAndRejectsRevokedPermit(t *testing.T) {
	s, fx, a, agent, _ := memorySyncFixture(t)
	m := createSyncExperience(t, s, a, agent, "exact source bytes")
	fileCall(t, s, a, "PATCH", "/memory/"+m.ID, map[string]any{"checksum": m.Checksum, "task_type": "issue"}, 200, &m)
	epoch := "one"
	s.AuthorizeWorkspaceFiles = func(context.Context, string) (string, error) { return epoch, nil }
	var op WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 202, &op)
	cmd, err := s.ClaimWorkspaceFile(context.Background(), op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.MemoryBundle.Entries[0].Content != m.Content || !strings.Contains(cmd.MemoryBundle.Entries[0].Summary, "Only for task type issue.") {
		t.Fatal("library lost source or applicability")
	}
	epoch = "two"
	if err = s.PermitWorkspaceFile(context.Background(), op.ID, cmd.ClaimToken); err == nil {
		t.Fatal("revoked sync still permitted")
	}
	fx.Exec(t, `UPDATE seeyon_agent_installation SET local_root='/different' WHERE agent_id=$1`, agent)
	if err = s.ReportWorkspaceFile(context.Background(), op.ID, protocol.WorkspaceFileReport{ClaimToken: cmd.ClaimToken, ErrorCode: "memory_sync_failed"}); err == nil {
		t.Fatal("changed root receipt accepted")
	}
}

func TestMemorySyncPublicEditInvalidatesOwnerProjectionAndLateReceipt(t *testing.T) {
	s, fx, a, agent, _ := memorySyncFixture(t)
	store := s.Store.(*Store)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_listing WHERE source_workspace_id=$1`, a.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_release WHERE listing_id IN (SELECT id FROM seeyon_agent_listing WHERE source_workspace_id=$1)`, a.WorkspaceID)
	op := storeOperation(t, store, fx, "awaiting_review")
	release, err := store.Publish(context.Background(), op, packageFixture())
	if err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(context.Background(), op.ID)
	if err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE seeyon_agent_installation SET release_id=$2 WHERE agent_id=$1`, agent, release)
	var entry Memory
	fileCall(t, s, a, "POST", "/memory", map[string]any{"listing_id": saved.Selection.ListingID, "kind": "rule", "title": "Public rule", "content": "public A", "load_mode": "always"}, 201, &entry)
	var first WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 202, &first)
	firstCmd, err := s.ClaimWorkspaceFile(context.Background(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	fileCall(t, s, a, "PATCH", "/memory/"+entry.ID, map[string]any{"checksum": entry.Checksum, "content": "public B"}, 200, &entry)
	var second WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 202, &second)
	secondCmd := completeSync(t, s, second.ID)
	// Reverse INSERT ordering: capture order, not enqueue latency, owns the pointer.
	fx.Exec(t, `UPDATE seeyon_workspace_file_operation SET created_at=now()+interval '1 hour' WHERE id=$1`, first.ID)
	late := protocol.WorkspaceFileReport{ClaimToken: firstCmd.ClaimToken, MemorySync: &protocol.MemorySyncResult{Checksum: firstCmd.MemoryChecksum, IndexPath: firstCmd.Root + "/.agents/multica/memory/" + agent + "/library/runs/" + first.ID + "/index.md", ConfirmedAt: time.Now().UTC().Format(time.RFC3339Nano)}}
	if err = s.ReportWorkspaceFile(context.Background(), first.ID, late); err != nil {
		t.Fatal(err)
	}
	state := syncState(t, s, a, agent)
	if state.Status != "synced" || state.ConfirmedChecksum != secondCmd.MemoryChecksum || state.OperationID != second.ID {
		t.Fatalf("late receipt promoted older source: %+v", state)
	}
	fileCall(t, s, a, "DELETE", "/memory/"+entry.ID, map[string]any{"checksum": entry.Checksum}, 200, nil)
	if state = syncState(t, s, a, agent); state.Status != "pending" {
		t.Fatal("public deletion did not invalidate receiver projection")
	}
}

func TestMemorySyncCleanupPreservesUnconfirmedLatestEvidence(t *testing.T) {
	s, fx, a, agent, _ := memorySyncFixture(t)
	createSyncExperience(t, s, a, agent, "current source")
	var confirmed WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 202, &confirmed)
	completeSync(t, s, confirmed.ID)
	var uncertain WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 202, &uncertain)
	if _, err := s.ClaimWorkspaceFile(context.Background(), uncertain.ID); err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE seeyon_workspace_file_operation SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE agent_id=$1`, agent)
	p, _ := s.fileHost()
	if err := p.Queries.SeeyonWorkspaceFileCleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	state := syncState(t, s, a, agent)
	if state.Status != "unconfirmed" || state.OperationID != uncertain.ID || state.ConfirmedChecksum == "" {
		t.Fatalf("cleanup resurrected older certainty: %+v", state)
	}
}

func TestMemorySyncStatusOmitsBodiesUnlessRequested(t *testing.T) {
	s, _, a, agent, _ := memorySyncFixture(t)
	createSyncExperience(t, s, a, agent, "EXACT_LOCAL_CONTENT_ONLY_ON_REQUEST")
	var op WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 202, &op)
	completeSync(t, s, op.ID)
	var metadata memorySyncState
	fileCall(t, s, a, "GET", "/memory/sync?agent_id="+agent, nil, 200, &metadata)
	full := syncState(t, s, a, agent)
	if len(metadata.Entries) != 0 || metadata.Status != "synced" || len(full.Entries) != 1 || metadata.DesiredChecksum != full.DesiredChecksum || metadata.ConfirmedChecksum != full.ConfirmedChecksum {
		t.Fatalf("metadata/body contract differs: metadata=%+v full=%+v", metadata, full)
	}
}

type memorySeedQueryTrace struct {
	packageReads atomic.Int64
	seedWrites   atomic.Int64
}

func (tr *memorySeedQueryTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	switch {
	case strings.HasPrefix(data.SQL, "-- name: SeeyonPlazaStoreGetRelease "):
		tr.packageReads.Add(1)
	case strings.HasPrefix(data.SQL, "-- name: SeeyonMemoryImportEntries "),
		strings.HasPrefix(data.SQL, "-- name: SeeyonMemoryUpdate "):
		tr.seedWrites.Add(1)
	}
	return ctx
}

func (*memorySeedQueryTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestMemorySyncStatusDoesNotReloadSeededRelease(t *testing.T) {
	s, fx, a, agent, _ := memorySyncFixture(t)
	store := s.Store.(*Store)
	ctx := context.Background()
	fx.Cleanup(t, `DELETE FROM seeyon_agent_listing WHERE source_workspace_id=$1`, a.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_release WHERE listing_id IN (SELECT id FROM seeyon_agent_listing WHERE source_workspace_id=$1)`, a.WorkspaceID)
	op := storeOperation(t, store, fx, "awaiting_review")
	pack := packageFixture()
	body := strings.Repeat("Keep this imported rule.\n", 2000)
	pack.Files = []File{{Path: "profile/rules.md", Content: body, SHA256: Digest([]byte(body))}}
	release, err := store.Publish(ctx, op, pack)
	if err != nil {
		t.Fatal(err)
	}
	fx.Exec(t, `UPDATE seeyon_agent_installation SET release_id=$2 WHERE agent_id=$1`, agent, release)

	trace := &memorySeedQueryTrace{}
	cfg := store.Pool.Config()
	cfg.ConnConfig.Tracer = trace
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store.Pool = pool

	// Simultaneous first reads of a release may overlap the initial seed import.
	const readers = 6
	start := make(chan struct{})
	checksums := make([]string, readers)
	var group sync.WaitGroup
	for i := range checksums {
		group.Go(func() {
			<-start
			_, checksum, e := s.libraryMemory(ctx, a, agent, NewID(), "/work/private", true)
			if e != nil {
				t.Errorf("first concurrent reader failed: %v", e)
			}
			checksums[i] = checksum
		})
	}
	close(start)
	group.Wait()
	for _, checksum := range checksums {
		if checksum == "" || checksum != checksums[0] {
			t.Fatalf("concurrent readers observed different source fingerprints: %v", checksums)
		}
	}
	reads, writes := trace.packageReads.Load(), trace.seedWrites.Load()
	if reads == 0 || writes == 0 {
		t.Fatal("initial release was not imported or tracer missed the seed path")
	}
	for range 3 {
		if state := syncState(t, s, a, agent); state.DesiredChecksum != checksums[0] {
			t.Fatalf("poll changed the source fingerprint: %+v", state)
		}
	}
	if trace.packageReads.Load() != reads || trace.seedWrites.Load() != writes {
		t.Fatal("status polling loaded the package or rewrote seeds after import")
	}

	saved, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	next := storeOperation(t, store, fx, "awaiting_review")
	next.Selection.ListingID = saved.Selection.ListingID
	experience := "Seed added in the next publication."
	pack.Files = append(pack.Files, File{Path: "knowledge/experience.md", Content: experience, SHA256: Digest([]byte(experience))})
	if _, err := store.Publish(ctx, next, pack); err != nil {
		t.Fatal(err)
	}
	state := syncState(t, s, a, agent)
	if state.DesiredChecksum == checksums[0] || trace.packageReads.Load() != reads+1 {
		t.Fatal("new release did not import its newly published seed")
	}
	if got := syncState(t, s, a, agent); got.DesiredChecksum != state.DesiredChecksum || trace.packageReads.Load() != reads+1 {
		t.Fatal("new release did not record its completed import")
	}
}

func TestWorkspaceSyncIncludesHistoricalSearchableExperiences(t *testing.T) {
	s, fx, a, agent, rt := memorySyncFixture(t)
	fx.Exec(t, `INSERT INTO seeyon_agent_memory(id,workspace_id,scope,scope_id,data,checksum)
SELECT id,$1::uuid,'agent',$2::uuid,jsonb_build_object('id',id,'agent_id',$2::text,'scope','agent',
 'kind','experience','source_type','upload','status',CASE WHEN i<=100 THEN 'active' WHEN i<=549 THEN 'searchable' ELSE 'disabled' END,
 'title','entry '||i,'content','verified fact','load_mode','on_demand','updated_by',$3::text),id::text
 FROM (SELECT i,gen_random_uuid() AS id FROM generate_series(1,550) i) src`, a.WorkspaceID, agent, a.UserID)

	var meta memorySyncState
	fileCall(t, s, a, "GET", "/memory/sync?agent_id="+agent, nil, 200, &meta)
	var op WorkspaceFileOperation
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 409, nil)
	fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-large-memory-library-v1"]'::jsonb) WHERE id=$1`, rt)
	fileCall(t, s, a, "POST", "/memory/sync", memorySyncInput{AgentID: agent, RequestID: NewID()}, 202, &op)
	cmd := completeSync(t, s, op.ID)
	if len(cmd.MemoryBundle.Entries) != 549 {
		t.Fatal(len(cmd.MemoryBundle.Entries))
	}
	delivery, err := agentmemory.MaterializeLibrary(t.Context(), t.TempDir(), *cmd.MemoryBundle, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer delivery.Release()
	index, err := os.ReadFile(delivery.IndexPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range cmd.MemoryBundle.Entries {
		relative := filepath.Join("experiences", entry.ID+".md")
		body, err := os.ReadFile(filepath.Join(filepath.Dir(delivery.IndexPath), relative))
		if err != nil || string(body) != entry.Content || !strings.Contains(string(index), filepath.ToSlash(relative)) || entry.Title == "entry 550" {
			t.Fatalf("unexpected synchronized file for %s: %v", entry.Title, err)
		}
	}
	full := syncState(t, s, a, agent)
	if len(full.Entries) != 549 || meta.DesiredChecksum != full.ConfirmedChecksum || full.Status != "synced" {
		t.Fatalf("sync count=%d status=%s", len(full.Entries), full.Status)
	}
}

func TestPortableSyncCapabilityBoundaries(t *testing.T) {
	for _, tc := range []struct {
		entries int
		want    string
	}{
		{agentmemory.MaxEntries, protocol.SeeyonMemorySyncCapability},
		{agentmemory.MaxEntries + 1, agentmemory.LargeMemoryLibraryCapability},
		{agentmemory.PreviousPortableEntries, agentmemory.LargeMemoryLibraryCapability},
		{agentmemory.PreviousPortableEntries + 1, agentmemory.ExpandedPortableLibraryCapability},
	} {
		if got := portableSyncCapability(tc.entries); got != tc.want {
			t.Fatalf("%d entries: got %q, want %q", tc.entries, got, tc.want)
		}
	}
}
