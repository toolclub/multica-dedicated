package agents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestExtractedExperienceDeliveryScopeAndReadingModes(t *testing.T) {
	f := newExtractFixture(t)
	const rule = "For all future cold-chain transfers, always verify the second depot seal before calculating the extension. The site-specific exception is COLD-79."
	const marker = "COLD-79"
	id := f.task(t, true, rule, "Completed.")
	cmd := f.claim(t, id)
	f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Depot seal", Content: rule, Evidence: rule, Reviewed: true}}})
	records := f.memories(t)
	if len(records) != 1 || records[0].Status != "active" {
		t.Fatalf("expected an automatically available experience, got %d", len(records))
	}
	f.fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, f.a.WorkspaceID)
	ctx := context.Background()
	load := func(task, viewer, project, prompt string) *agentmemory.Bundle {
		b, err := f.h.Store.MemoryDelivery(ctx, f.a.WorkspaceID, f.agent, f.a.UserID, viewer, task, project, "chat", prompt, "", false)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	newTask := func() string {
		return f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "originator_user_id": f.a.UserID, "accountable_user_id": f.a.UserID})
	}
	frozen := newTask()
	b := load(frozen, f.a.UserID, f.project, "Calculate a depot extension")
	if b == nil || len(b.Entries) != 1 || b.Entries[0].Selected || b.Entries[0].LoadMode != "on_demand" {
		t.Fatal("automatic experience did not use the on-demand index")
	}
	root := t.TempDir()
	delivery, err := agentmemory.Materialize(ctx, root, *b)
	if err != nil {
		t.Fatal(err)
	}
	defer delivery.Release()
	if strings.Contains(delivery.Instructions, marker) || !strings.Contains(delivery.Instructions, delivery.IndexPath) {
		t.Fatal("cold turn should point at index and omit the private rule body")
	}
	body, err := os.ReadFile(filepath.Join(filepath.Dir(delivery.IndexPath), "experiences", records[0].ID+".md"))
	if err != nil || !strings.Contains(string(body), marker) {
		t.Fatalf("missing on-demand evidence: %v", err)
	}
	prior := agentmemory.BuildPriorDelivery(*b)
	unchanged := load(newTask(), f.a.UserID, f.project, "A routine greeting")
	resume := agentmemory.ResumedInstructions(*unchanged, filepath.Dir(delivery.IndexPath), prior)
	if strings.Contains(resume, marker) || !strings.Contains(resume, "index.md") {
		t.Fatal("repeat turn included private body instead of index")
	}
	for _, scope := range []struct{ viewer, project string }{{f.a.UserID, NewID()}, {NewID(), f.project}} {
		if visible := load(newTask(), scope.viewer, scope.project, "Find depot rule"); visible != nil && len(visible.Entries) != 0 {
			t.Fatal("experience crossed project or viewer boundary")
		}
	}
	f.fx.Exec(t, `UPDATE seeyon_agent_memory SET deleted=true WHERE id=$1`, records[0].ID)
	removed := load(newTask(), f.a.UserID, f.project, "Calculate a depot extension")
	if removed == nil || len(removed.Entries) != 0 || !strings.Contains(agentmemory.ResumedInstructions(*removed, filepath.Dir(delivery.IndexPath), prior), "do NOT follow any earlier Agent memory") {
		t.Fatal("revocation did not reach the resumed turn")
	}
	if retry := load(frozen, f.a.UserID, f.project, "retry"); retry.ContentChecksum != b.ContentChecksum {
		t.Fatal("same task retry changed its frozen input")
	}
}
