package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// Follow the original selected public records through the same install receipt,
// registration and task snapshot used by the worker and daemon.
func assertLargeExperienceInstall(t *testing.T, h *PlatformHost, fx *testutil.Fixture, a Actor, rt string, release Operation, public map[string]Memory) {
	t.Helper()
	ctx := context.Background()
	runtime, err := h.runtime(ctx, a, Selection{RuntimeID: rt, WorkspaceID: a.WorkspaceID})
	if err != nil {
		t.Fatal(err)
	}
	op := Operation{ID: NewID(), TaskID: NewID(), OwnerID: a.UserID, WorkspaceID: a.WorkspaceID, Kind: "install", State: "installed",
		Selection: Selection{ListingID: release.Selection.ListingID, Root: t.TempDir(), RuntimeID: rt, WorkspaceID: a.WorkspaceID, Name: "Published experience installation", RequestKey: NewID()},
		Context:   Context{DaemonID: runtime.DaemonID.String, Provider: "codex"}, ReleaseID: release.ReleaseID}
	if _, err := h.Store.installationMemory(ctx, op); err == nil {
		t.Fatal("old runtime installed a library too large for its first task")
	}
	fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_build_object('capabilities',jsonb_build_array('seeyon-indexed-experiences-v1')) WHERE id=$1`, rt)
	b, err := h.Store.installationMemory(ctx, op)
	if err != nil {
		t.Fatal(err)
	}
	op.Context.MemoryBundle = b
	rece := Receipt{ResolvedRoot: op.Selection.Root, PackageSHA256: strings.Repeat("a", 64), MemoryFiles: map[string]string{}}
	var index string
	contents := map[string]string{}
	for _, f := range InstallationMemoryFiles(op) {
		rece.MemoryFiles[f.Path] = f.SHA256
		if strings.HasSuffix(f.Path, "/index.md") {
			index = f.Content
		}
		contents[filepath.Base(f.Path)] = f.Content
	}
	for _, m := range public {
		if !strings.Contains(index, m.Title) || contents[m.ID+".md"] != m.Content {
			t.Fatalf("missing installation experience %s", m.ID)
		}
	}
	if err = validateMemoryReceipt(op, rece); err != nil {
		t.Fatal(err)
	}
	if _, _, err = h.Store.CreateOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	id, err := h.Register(ctx, a, op, packageFixture(), rece)
	if err != nil {
		t.Fatal(err)
	}
	fx.Cleanup(t, "DELETE FROM agent WHERE id=$1", id)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1", a.WorkspaceID)
	service := Service{Store: h.Store, Host: h}
	library, _, err := service.libraryMemory(ctx, a, id, NewID(), t.TempDir(), false)
	if err != nil || len(library.Entries) < len(public) {
		t.Fatalf("large standalone sync: %v", err)
	}
	sync, err := agentmemory.MaterializeLibrary(ctx, library.Root, *library, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	sync.Release()
	task := fx.Task(t, id, testutil.Cols{"runtime_id": rt, "originator_user_id": a.UserID, "accountable_user_id": a.UserID})
	if _, err = h.Store.MemoryDelivery(ctx, a.WorkspaceID, id, a.UserID, "", task, "", "issue", "", "", false); err == nil {
		t.Fatal("oversize public library silently accepted by legacy claim")
	} else {
		var api *APIError
		if !errors.As(err, &api) || api.Code != "memory_runtime_upgrade_required" {
			t.Fatal(err)
		}
	}
	next, err := h.Store.MemoryDelivery(ctx, a.WorkspaceID, id, a.UserID, "", task, "", "issue", "", "", true)
	if err != nil || next == nil {
		t.Fatalf("public task capture failed: %v", err)
	}
	root := t.TempDir()
	d, err := agentmemory.Materialize(ctx, root, *next)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release()
	idx, err := os.ReadFile(d.IndexPath)
	if err != nil {
		t.Fatal(err)
	}
	visited := 0
	for _, e := range next.Entries {
		m, published := public[e.Title]
		if !published {
			continue
		}
		if e.Selected || e.ID != m.ID || e.Scope != "listing" || e.LoadMode != "on_demand" || !strings.Contains(string(idx), m.Title) || strings.Contains(d.Instructions, m.Content) {
			t.Fatal("invalid task projection", e.ID)
		}
		body, err := os.ReadFile(filepath.Join(filepath.Dir(d.IndexPath), "experiences", e.ID+".md"))
		if err != nil || string(body) != m.Content {
			t.Fatal("missing task body", e.ID, err)
		}
		visited++
	}
	if visited != len(public) {
		t.Fatalf("task retained %d of %d experiences", visited, len(public))
	}
}

func TestPublicLibraryBudgetRejectsTruncation(t *testing.T) {
	rows := make([]Memory, agentmemory.MaxPublicLibraryEntries)
	for i := range rows {
		rows[i] = Memory{ID: NewID(), Scope: "listing", Kind: "experience", Status: "active", LoadMode: "on_demand", Title: "可按需读取", Content: "完整正文"}
	}
	if err := checkPublicMemoryBudget(rows); err != nil {
		t.Fatal(err)
	}
	if err := checkPublicMemoryBudget(append(rows, rows[0])); err == nil {
		t.Fatal("accepted oversize publication")
	}
	for i := range rows {
		rows[i].Summary = strings.Repeat("界", 600)
	}
	if err := checkPublicMemoryBudget(rows); err == nil {
		t.Fatal("accepted a library with an unreadable standalone index")
	}
}
