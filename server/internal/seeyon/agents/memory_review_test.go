package agents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestMemoryLargePublicPrivateAndLegacyBundlesRemainDeliverable(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	fx.User(t, "Memory reviewer", "memory-review-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	op := storeOperation(t, store, fx, "awaiting_review")
	pack := packageFixture()
	rule := strings.Repeat("r", MaxFileBytes)
	experience := strings.Repeat("e", MaxFileBytes)
	pack.Files = []File{{Path: "profile/rules.md", Content: rule, SHA256: Digest([]byte(rule))}, {Path: "knowledge/experience.md", Content: experience, SHA256: Digest([]byte(experience))}}
	release, err := store.Publish(ctx, op, pack)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt := fx.Runtime(t, "Memory review runtime")
	agent := fx.Agent(t, "Memory review Agent", rt)
	fx.InsertNoID(t, "seeyon_agent_installation", testutil.Cols{"agent_id": agent, "operation_id": op.ID, "owner_id": fx.UserID, "workspace_id": fx.WorkspaceID, "runtime_id": rt, "daemon_id": "review-daemon", "local_root": "/workspace", "release_id": release, "package_sha256": strings.Repeat("a", 64)}, "agent_id=$1", agent)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, fx.WorkspaceID)
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	for i := 0; i < 17; i++ {
		input := memoryInput{AgentID: agent, Kind: "experience", Title: "Private historical experience", Content: strings.Repeat("p", 32*1024), LoadMode: "on_demand", Status: "active"}
		memoryCall(t, service, "POST", "/memory", input, 201, nil)
		input.AgentID = ""
		input.ListingID = saved.Selection.ListingID
		input.Title = "Public historical experience"
		input.Content = strings.Repeat("e", 32*1024)
		memoryCall(t, service, "POST", "/memory", input, 201, nil)
	}
	newTask := func(originator string) string {
		return fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "originator_user_id": originator, "accountable_user_id": originator})
	}
	bundle, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, newTask(fx.UserID), "", "issue", "", "/workspace", false)
	if err != nil {
		t.Fatalf("accepted data cannot dispatch: %v", err)
	}
	raw, _ := json.Marshal(bundle)
	if len(raw) <= 512*1024 || len(raw) > agentmemory.MaxBundleBytes {
		t.Fatalf("unexpected review fixture size %d", len(raw))
	}
	if err = agentmemory.Validate(*bundle, fx.WorkspaceID, agent, bundle.TaskID); err != nil {
		t.Fatal(err)
	}
	ruleBytes, required := 0, 0
	for _, entry := range bundle.Entries {
		if entry.Kind == "rule" {
			ruleBytes += len(entry.Content)
			if !entry.Selected {
				t.Fatal("mandatory legacy rule became optional")
			}
			if entry.RequiredRead {
				required++
			}
		}
	}
	if ruleBytes != len(rule) || required == 0 {
		t.Fatalf("lost legacy rules: bytes=%d required=%d", ruleBytes, required)
	}
	other := fx.User(t, "Other invoker", "memory-other-"+NewID()+"@example.test")
	foreign, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, other, newTask(other), "", "issue", "", "/workspace", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range foreign.Entries {
		if entry.Scope == "agent" || strings.Contains(entry.Title, "Private") {
			t.Fatal("private experience reached another invoker")
		}
	}
	install := Operation{ID: NewID(), TaskID: newTask(fx.UserID), OwnerID: fx.UserID, WorkspaceID: fx.WorkspaceID, Selection: Selection{ListingID: saved.Selection.ListingID, TargetAgentID: agent, Root: "/workspace"}}
	if _, err = store.installationMemory(ctx, install); err != nil {
		t.Fatalf("large valid installation blocked: %v", err)
	}
}

func TestMemoryPartialPatchAndNonpublicVisibility(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, store, fx, "awaiting_review")
	pack := packageFixture()
	if _, err := store.Publish(ctx, op, pack); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	input := memoryInput{ListingID: saved.Selection.ListingID, Kind: "experience", Title: strings.Repeat("🧠", 160), Summary: strings.Repeat("🧠", 600), Content: "Preserve this full content", Category: "Review", Tags: []string{"keep"}, LoadMode: "matched", Status: "active"}
	var entry Memory
	memoryCall(t, service, "POST", "/memory", input, 201, &entry)
	memoryCall(t, service, "PATCH", "/memory/"+entry.ID, map[string]any{"checksum": entry.Checksum, "title": "Renamed"}, 200, &entry)
	if entry.Content != input.Content || entry.Summary != input.Summary || entry.LoadMode != "matched" || len(entry.Tags) != 1 || entry.Category != "Review" {
		t.Fatalf("PATCH reset omitted fields: %+v", entry)
	}
	for _, status := range []string{"pending", "disabled"} {
		input.Title = status
		input.Status = status
		memoryCall(t, service, "POST", "/memory", input, 201, nil)
	}
	h.actor.UserID = NewID()
	var result memoryList
	memoryCall(t, service, "GET", "/memory?listing_id="+saved.Selection.ListingID, nil, 200, &result)
	for _, m := range result.Items {
		if m.Status != "active" {
			t.Fatal("nonowner read unpublished memory")
		}
	}
}

func TestMemoryWireBudgetChecksEscapedBytesBeforeSaving(t *testing.T) {
	entries := []Memory{}
	for i := 0; i < 18; i++ {
		entries = append(entries, Memory{ID: NewID(), Kind: "experience", Title: "escaped", Content: strings.Repeat("<", 32*1024), Scope: "listing", Status: "active", LoadMode: "on_demand"})
	}
	candidate := Memory{Kind: "experience", Title: "extra", Content: strings.Repeat("<", 32*1024), Scope: "listing", Status: "active", LoadMode: "on_demand"}
	if err := checkMemorySaveBudget(entries, candidate); err == nil {
		t.Fatal("accepted escaped JSON beyond source wire budget")
	}
	candidate.Status = "disabled"
	if err := checkMemorySaveBudget(entries, candidate); err != nil {
		t.Fatal("disabled content counted in delivery", err)
	}
}

func TestMemoryRetentionCompactsTerminalBodiesAndPreservesActiveAndArchivedKnowledge(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	q := db.New(store.Pool)
	fx.User(t, "Retention owner", "retention-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	rt := fx.Runtime(t, "Retention runtime")
	agent := fx.Agent(t, "Retention Agent", rt)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE workspace_id=$1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, fx.WorkspaceID)
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	var memory Memory
	memoryCall(t, service, "POST", "/memory", memoryInput{AgentID: agent, Kind: "experience", Title: "Retained knowledge", Content: "PRIVATE RETENTION BODY", LoadMode: "on_demand", Status: "active"}, 201, &memory)
	now := time.Now().UTC()
	tasks := []string{}
	for i := 0; i < 3; i++ {
		id := fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "originator_user_id": fx.UserID, "accountable_user_id": fx.UserID})
		if _, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, id, "", "issue", "", "/workspace", false); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, id)
		fx.Exec(t, `UPDATE seeyon_agent_memory_delivery SET created_at=$2 WHERE task_id=$1`, id, now.Add(-time.Hour))
	}
	fx.Exec(t, `UPDATE agent_task_queue SET status='completed',completed_at=$2 WHERE id=$1`, tasks[0], now.Add(-30*time.Minute))
	fx.Exec(t, `DELETE FROM agent_task_queue WHERE id=$1`, tasks[2])
	if _, err := store.PruneMemory(ctx, now); err != nil {
		t.Fatal(err)
	}
	row, err := q.SeeyonMemoryDeliveryView(ctx, db.SeeyonMemoryDeliveryViewParams{TaskID: tasks[0], WorkspaceID: fx.WorkspaceID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(row.Data), "PRIVATE RETENTION BODY") {
		t.Fatal("terminal full body not compacted")
	}
	active, err := q.SeeyonMemoryDeliveryGet(ctx, db.SeeyonMemoryDeliveryGetParams{TaskID: tasks[1], WorkspaceID: fx.WorkspaceID, AgentID: agent})
	if err != nil || !strings.Contains(string(active), "PRIVATE RETENTION BODY") {
		t.Fatal("active snapshot was compacted", err)
	}
	var count int
	if err = store.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_memory_delivery WHERE task_id=$1`, tasks[2]).Scan(&count); err != nil || count != 0 {
		t.Fatal("deleted task snapshot retained", err)
	}
	fx.Exec(t, `UPDATE agent SET archived_at=now() WHERE id=$1`, agent)
	if _, err = store.PruneMemory(ctx, now); err != nil {
		t.Fatal(err)
	}
	if _, err = q.SeeyonMemoryGet(ctx, db.SeeyonMemoryGetParams{ID: memory.ID, WorkspaceID: fx.WorkspaceID}); err != nil {
		t.Fatal("archived Agent durable memory lost", err)
	}
	fx.Exec(t, `UPDATE seeyon_agent_memory_delivery SET created_at=$2 WHERE task_id=$1`, tasks[0], now.Add(-31*24*time.Hour))
	if _, err = store.PruneMemory(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err = store.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_memory_delivery WHERE task_id=$1`, tasks[0]).Scan(&count); err != nil || count != 0 {
		t.Fatal("expired metadata retained", err)
	}
}

func TestMemoryRetentionDrainsMultipleBatchesInOnePlan(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	fx.User(t, "Backlog owner", "retention-backlog-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	rt := fx.Runtime(t, "Backlog runtime")
	agent := fx.Agent(t, "Backlog agent", rt)
	now := time.Now().UTC()
	// A five-minute plan needs to keep up with at least 30 terminal deliveries
	// per minute at both retention stages.
	const deliveriesPerStage = 151
	for i := 0; i < 2*deliveriesPerStage; i++ {
		task := fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "status": "completed", "completed_at": now.Add(-time.Hour), "originator_user_id": fx.UserID, "accountable_user_id": fx.UserID})
		created := now.Add(-time.Hour)
		if i >= deliveriesPerStage {
			created = now.Add(-31 * 24 * time.Hour)
		}
		fx.Exec(t, `INSERT INTO seeyon_agent_memory_delivery (task_id,workspace_id,agent_id,data,created_at)
		   VALUES ($1,$2,$3,'{"entries":[{"content":"BODY","summary":"SUMMARY","checksum":"evidence"}]}'::jsonb,$4)`,
			task, fx.WorkspaceID, agent, created)
	}
	if _, err := store.PruneMemory(ctx, now); err != nil {
		t.Fatal(err)
	}
	var retained, compacted int
	if err := store.Pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (
	  WHERE compacted_at IS NOT NULL AND data->'entries'->0 = '{"checksum":"evidence"}'::jsonb
	) FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, fx.WorkspaceID).Scan(&retained, &compacted); err != nil {
		t.Fatal(err)
	}
	if retained != deliveriesPerStage || compacted != deliveriesPerStage {
		t.Fatalf("first plan left a backlog: retained %d, compacted %d, expected %d of each", retained, compacted, deliveriesPerStage)
	}
}

func TestMemoryAuditMetadataVisibilityAndRetention(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, store, fx, "awaiting_review")
	pack := packageFixture()
	if _, err := store.Publish(ctx, op, pack); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	var entry Memory
	input := memoryInput{ListingID: saved.Selection.ListingID, Kind: "experience", Title: "Public entry", Content: "FULL_BODY_NOT_IN_AUDIT", Status: "active", LoadMode: "on_demand"}
	memoryCall(t, service, "POST", "/memory", input, 201, &entry)
	initial := entry.Checksum
	memoryCall(t, service, "PATCH", "/memory/"+entry.ID, map[string]any{"checksum": entry.Checksum, "title": "Updated public entry"}, 200, &entry)
	input.Title = "Private pending title"
	input.Status = "pending"
	memoryCall(t, service, "POST", "/memory", input, 201, nil)
	var result struct {
		Items []memoryEvent `json:"items"`
	}
	url := "/memory/events?listing_id=" + saved.Selection.ListingID
	memoryCall(t, service, "GET", url, nil, 200, &result)
	if len(result.Items) != 3 {
		t.Fatalf("missing audit records: %+v", result)
	}
	found := false
	for _, e := range result.Items {
		if e.Action == "updated" {
			found = true
			if e.PreviousChecksum != initial || e.Checksum != entry.Checksum || e.ActorID != fx.UserID {
				t.Fatal("incorrect audit identity/checksums")
			}
		}
	}
	if !found {
		t.Fatal("update event missing")
	}
	h.actor.UserID = NewID()
	memoryCall(t, service, "GET", url, nil, 200, &result)
	if len(result.Items) != 2 {
		t.Fatalf("public audit leaked pending title: %+v", result)
	}
	h.actor.UserID = fx.UserID
	memoryCall(t, service, "DELETE", "/memory/"+entry.ID, map[string]any{"checksum": entry.Checksum}, 200, nil)
	h.actor.UserID = NewID()
	memoryCall(t, service, "GET", url, nil, 200, &result)
	if len(result.Items) != 0 {
		t.Fatal("nonowner saw deleted/pending event titles")
	}
	var raw []byte
	if err = store.Pool.QueryRow(ctx, `SELECT row_to_json(e)::jsonb FROM seeyon_agent_memory_event e WHERE memory_id=$1 LIMIT 1`, entry.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "FULL_BODY_NOT_IN_AUDIT") {
		t.Fatal("audit contains body history")
	}
	fx.Exec(t, `UPDATE seeyon_agent_memory_event SET created_at=now()-interval '31 days' WHERE workspace_id=$1`, fx.WorkspaceID)
	if _, err = store.PruneMemory(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = store.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_memory_event WHERE workspace_id=$1`, fx.WorkspaceID).Scan(&count); err != nil || count != 0 {
		t.Fatal("expired audit retained", err)
	}
}

func TestMemoryOlderSnapshotCannotLeakPrivateEntriesWhenNonownerResumes(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	fx.User(t, "Snapshot owner", "snapshot-owner-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	other := fx.User(t, "Snapshot caller", "snapshot-caller-"+NewID()+"@example.test")
	rt := fx.Runtime(t, "Snapshot runtime")
	agent := fx.Agent(t, "Snapshot Agent", rt)
	task := fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "originator_user_id": other, "accountable_user_id": other})
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	memoryCall(t, service, "POST", "/memory", memoryInput{AgentID: agent, Kind: "experience", Title: "Owner-only title", Content: "Owner-only private body", LoadMode: "on_demand", Status: "active"}, 201, nil)
	// The old implementation used the owner for every caller; reproduce its persisted bytes.
	old, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, task, "", "chat", "", "/workspace", false)
	if err != nil || len(old.Entries) != 1 {
		t.Fatal("fixture", err)
	}
	fx.Exec(t, `UPDATE seeyon_agent_memory_delivery SET delivered_at=now() WHERE task_id=$1`, task)
	resumed, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, other, task, "", "chat", "", "/workspace", false)
	if err != nil || len(resumed.Entries) != 0 || resumed.Checksum == old.Checksum {
		t.Fatalf("private old snapshot was retained: %v", err)
	}
	raw, err := db.New(store.Pool).SeeyonMemoryDeliveryGet(ctx, db.SeeyonMemoryDeliveryGetParams{TaskID: task, WorkspaceID: fx.WorkspaceID, AgentID: agent})
	if err != nil || strings.Contains(string(raw), "Owner-only") {
		t.Fatal("unredacted stored snapshot", err)
	}
	var delivered bool
	if err = store.Pool.QueryRow(ctx, `SELECT delivered_at IS NOT NULL FROM seeyon_agent_memory_delivery WHERE task_id=$1`, task).Scan(&delivered); err != nil || delivered {
		t.Fatal("old receipt falsely attests new redacted snapshot", err)
	}
}

func TestMemoryNewPublicationCannotOverflowExistingPublicMemory(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	op := storeOperation(t, store, fx, "awaiting_review")
	pack := packageFixture()
	if _, err := store.Publish(ctx, op, pack); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	input := memoryInput{ListingID: saved.Selection.ListingID, Kind: "experience", Title: "Reviewed manual content", Content: strings.Repeat("<", 32*1024), LoadMode: "on_demand", Status: "active"}
	for i := 0; i < 18; i++ {
		memoryCall(t, service, "POST", "/memory", input, 201, nil)
	}
	memoryCall(t, service, "POST", "/memory", input, 400, nil)
	next := storeOperation(t, store, fx, "awaiting_review")
	next.Selection.ListingID = saved.Selection.ListingID
	newRules := strings.Repeat("r", MaxFileBytes)
	pack.Files = []File{{Path: "profile/rules.md", Content: newRules, SHA256: Digest([]byte(newRules))}}
	if _, err = store.Publish(ctx, next, pack); err == nil {
		t.Fatal("publication bypassed public delivery budget")
	}
	var result memoryList
	memoryCall(t, service, "GET", "/memory?listing_id="+saved.Selection.ListingID, nil, 200, &result)
	if len(result.Items) != 18 {
		t.Fatal("failed publication mutated live memory")
	}
}

func TestMemoryRuntimeSupportRequiresCurrentTransportCapability(t *testing.T) {
	if memoryRuntimeSupported([]byte(`{"capabilities":["seeyon-agent-memory-v1"]}`)) {
		t.Fatal("old v1 client advertised support for larger/newer bundles")
	}
	if !memoryRuntimeSupported([]byte(`{"capabilities":["seeyon-agent-memory-v1","seeyon-agent-memory-v2"]}`)) {
		t.Fatal("current client capability not recognized")
	}
	if memoryRuntimeSupported([]byte(`{"capabilities":"unknown"}`)) {
		t.Fatal("malformed metadata trusted")
	}
}

func TestMemoryRetentionKeepsPrivateSessionMarkerUntilSessionRetired(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	fx.User(t, "Marker owner", "marker-owner-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	colleague := fx.User(t, "Marker colleague", "marker-col-"+NewID()+"@example.test")
	rt := fx.Runtime(t, "Marker runtime")
	agent := fx.Agent(t, "Marker agent", rt)
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}
	memoryCall(t, service, "POST", "/memory", memoryInput{AgentID: agent, Kind: "experience", Title: "Secret rule", Content: "SECRET_BODY", LoadMode: "always", Status: "active"}, 201, nil)

	now := time.Now().UTC()
	privTask := fx.Task(t, agent, testutil.Cols{
		"runtime_id":          rt,
		"originator_user_id":  fx.UserID,
		"accountable_user_id": fx.UserID,
		"status":              "completed",
		"completed_at":        now.Add(-31 * 24 * time.Hour),
		"session_id":          "still-resumable-private-sess",
	})
	if _, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, privTask, "", "chat", "", "/workspace", false); err != nil {
		t.Fatal(err)
	}
	pubTask := fx.Task(t, agent, testutil.Cols{
		"runtime_id":          rt,
		"originator_user_id":  colleague,
		"accountable_user_id": colleague,
		"status":              "completed",
		"completed_at":        now.Add(-31 * 24 * time.Hour),
		"session_id":          "known-public-sess",
	})
	if _, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, colleague, pubTask, "", "chat", "", "/workspace", false); err != nil {
		t.Fatal(err)
	}
	pubRecentTask := fx.Task(t, agent, testutil.Cols{
		"runtime_id":          rt,
		"originator_user_id":  colleague,
		"accountable_user_id": colleague,
		"status":              "completed",
		"completed_at":        now.Add(-time.Hour),
		"session_id":          "known-public-sess",
	})
	if _, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, colleague, pubRecentTask, "", "chat", "", "/workspace", false); err != nil {
		t.Fatal(err)
	}
	// Backdate both the private turn and the first turn of the long-running public session past the 30-day metadata cutoff.
	fx.Exec(t, `UPDATE seeyon_agent_memory_delivery SET created_at=$2 WHERE task_id IN ($1,$3)`, privTask, now.Add(-31*24*time.Hour), pubTask)

	if _, err := store.PruneMemory(ctx, now); err != nil {
		t.Fatal(err)
	}
	// Body must be compacted, and minimal compacted markers for BOTH active private and active long-running public sessions must survive while resumable.
	var retained int
	if err := store.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_memory_delivery WHERE task_id IN ($1,$2) AND compacted_at IS NOT NULL`, privTask, pubTask).Scan(&retained); err != nil || retained != 2 {
		t.Fatalf("active resumable session markers pruned before retirement: count=%d err=%v", retained, err)
	}
	hasPriv, err := store.UnsafeMemoryContinuation(ctx, fx.WorkspaceID, fx.WorkspaceID, agent, fx.UserID, "still-resumable-private-sess", "", "", false)
	if err != nil || !hasPriv {
		t.Fatalf("expired private session lost protection: hasPriv=%v err=%v", hasPriv, err)
	}
	pubPriv, err := store.UnsafeMemoryContinuation(ctx, fx.WorkspaceID, fx.WorkspaceID, agent, fx.UserID, "known-public-sess", "", "", false)
	if err != nil || pubPriv {
		t.Fatalf("long-running public session (>30d first turn) falsely blocked: pubPriv=%v err=%v", pubPriv, err)
	}

	// Once sessions are retired, retention safely prunes their expired compacted markers.
	fx.Task(t, agent, testutil.Cols{
		"runtime_id":         rt,
		"status":             "completed",
		"retired_session_id": "still-resumable-private-sess",
	})
	fx.Task(t, agent, testutil.Cols{
		"runtime_id":         rt,
		"status":             "completed",
		"retired_session_id": "known-public-sess",
	})
	if _, err := store.PruneMemory(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err := store.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_memory_delivery WHERE task_id IN ($1,$2)`, privTask, pubTask).Scan(&retained); err != nil || retained != 0 {
		t.Fatalf("retired session markers were not pruned: count=%d err=%v", retained, err)
	}

	// Pre-upgrade pruned owner session whose private memory row was later removed
	// must STILL fail closed when a non-owner attempts to resume it.
	legacyOwnerSess := "pre-upgrade-pruned-owner-sess"
	fx.Task(t, agent, testutil.Cols{
		"runtime_id":          rt,
		"originator_user_id":  fx.UserID,
		"accountable_user_id": fx.UserID,
		"status":              "completed",
		"session_id":          legacyOwnerSess,
	})
	fx.Exec(t, `DELETE FROM seeyon_agent_memory WHERE scope_id=$1`, agent)
	fx.Exec(t, `DELETE FROM seeyon_agent_memory_delivery WHERE agent_id=$1`, agent)
	fx.Exec(t, `DELETE FROM seeyon_agent_memory_event WHERE scope_id=$1`, agent)
	legacyPriv, err := store.UnsafeMemoryContinuation(ctx, fx.WorkspaceID, fx.WorkspaceID, agent, fx.UserID, legacyOwnerSess, "", "", false)
	if err != nil || !legacyPriv {
		t.Fatalf("pre-upgrade owner session with deleted memory/delivery must fail closed: legacyPriv=%v err=%v", legacyPriv, err)
	}
	// Plain non-owner session with zero memory/delivery/event history remains resumable.
	plainColSess := "plain-colleague-sess"
	fx.Task(t, agent, testutil.Cols{
		"runtime_id":          rt,
		"originator_user_id":  colleague,
		"accountable_user_id": colleague,
		"status":              "completed",
		"session_id":          plainColSess,
	})
	plainColPriv, err := store.UnsafeMemoryContinuation(ctx, fx.WorkspaceID, fx.WorkspaceID, agent, fx.UserID, plainColSess, "", "", false)
	if err != nil || plainColPriv {
		t.Fatalf("plain non-owner session unexpectedly blocked: plainColPriv=%v err=%v", plainColPriv, err)
	}
}

func TestMemoryPriorDeliveryDetectsSummaryEditAfterCompaction(t *testing.T) {
	store, fx := plazaStoreFixture(t)
	ctx := context.Background()
	fx.User(t, "Summary owner", "summary-owner-"+NewID()+"@example.test", testutil.Cols{"id": fx.UserID})
	fx.Member(t, fx.WorkspaceID, fx.UserID, "member")
	rt := fx.Runtime(t, "Summary runtime")
	agent := fx.Agent(t, "Summary agent", rt)
	h := &fakeHost{actor: Actor{UserID: fx.UserID, WorkspaceID: fx.WorkspaceID, Human: true}}
	service := &Service{Store: store, Host: h}

	var entry Memory
	memoryCall(t, service, "POST", "/memory", memoryInput{
		AgentID: agent, Kind: "experience", Title: "Cache Tip",
		Summary: "Original summary v1", Content: "Full body stays the same",
		LoadMode: "always", Status: "active",
	}, 201, &entry)

	now := time.Now().UTC()
	t1 := fx.Task(t, agent, testutil.Cols{
		"runtime_id": rt, "originator_user_id": fx.UserID, "accountable_user_id": fx.UserID,
		"status": "completed", "completed_at": now.Add(-30 * time.Minute), "session_id": "summary-sess",
	})
	b1, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, t1, "", "chat", "", "/workspace", false)
	if err != nil || b1 == nil {
		t.Fatalf("turn 1 delivery failed: %v", err)
	}
	fx.Exec(t, `UPDATE seeyon_agent_memory_delivery SET created_at=$2 WHERE task_id=$1`, t1, now.Add(-time.Hour))
	if _, err := store.PruneMemory(ctx, now); err != nil {
		t.Fatal(err)
	}

	// Edit ONLY the experience summary.
	memoryCall(t, service, "PATCH", "/memory/"+entry.ID, map[string]any{
		"summary":  "Updated summary v2 after compaction",
		"checksum": entry.Checksum,
	}, 200, &entry)

	t2 := fx.Task(t, agent, testutil.Cols{
		"runtime_id": rt, "originator_user_id": fx.UserID, "accountable_user_id": fx.UserID,
		"status": "dispatched",
	})
	b2, err := store.MemoryDelivery(ctx, fx.WorkspaceID, agent, fx.UserID, fx.UserID, t2, "", "chat", "", "/workspace", false)
	if err != nil || b2 == nil {
		t.Fatalf("turn 2 delivery failed: %v", err)
	}
	prior, err := store.PriorSessionMemoryDelivery(ctx, fx.WorkspaceID, agent, t2, "summary-sess")
	if err != nil || prior == nil {
		t.Fatalf("PriorSessionMemoryDelivery after compaction failed: prior=%+v err=%v", prior, err)
	}
	if len(prior.Entries) != 1 || prior.Entries[0].SummaryChecksum != agentmemory.Digest("Original summary v1") {
		t.Fatalf("compacted prior missing server-side summary checksum: %+v", prior.Entries)
	}
	delta := agentmemory.ResumedInstructions(*b2, "/run-2", prior)
	if !strings.Contains(delta, "Updated summary v2 after compaction") {
		t.Fatalf("summary-only edit after compaction missed in resumed delta:\n%s", delta)
	}
}
