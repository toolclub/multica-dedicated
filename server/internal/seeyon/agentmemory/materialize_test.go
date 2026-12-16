package agentmemory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func memoryBundle() Bundle {
	b := Bundle{Format: Format, AgentID: uuid.NewString(), WorkspaceID: uuid.NewString(), TaskID: uuid.NewString(), CapturedAt: time.Now().UTC().Format(time.RFC3339Nano), Entries: []Entry{
		{ID: uuid.NewString(), Kind: "rule", Title: "Verify", Content: "Run the focused tests.", LoadMode: "always", Scope: "listing", Selected: true},
		{ID: uuid.NewString(), Kind: "experience", Title: "A prior fix", Summary: "Check the cache key.", Content: "Detailed evidence retained outside inline context.", LoadMode: "on_demand", Scope: "agent"},
	}}
	for i := range b.Entries {
		b.Entries[i].Checksum = Digest(b.Entries[i].Content)
	}
	b.Seal()
	return b
}

func TestMaterializeSnapshotAndCurrent(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	d, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Release)
	if !strings.Contains(d.Instructions, b.Entries[0].Content) || strings.Contains(d.Instructions, b.Entries[1].Content) {
		t.Fatal("required rules must be inline, experience bodies on demand")
	}
	if _, err := os.Stat(d.IndexPath); err != nil {
		t.Fatal(err)
	}
	repeat, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatalf("idempotent replay: %v", err)
	}
	t.Cleanup(repeat.Release)
	old := b
	b.TaskID = uuid.NewString()
	b.CapturedAt = time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)
	b.Entries = nil
	b.Seal()
	next, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(next.Release)
	replayed, err := Materialize(context.Background(), root, old)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(replayed.Release)
	data, err := os.ReadFile(filepath.Join(root, ".agents/multica/memory", b.AgentID, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.TaskID != b.TaskID {
		t.Fatal("late old run overwrote current memory pointer")
	}
	content, err := os.ReadFile(filepath.Join(filepath.Dir(d.IndexPath), entryPath(old.Entries[0])))
	if err != nil || string(content) != old.Entries[0].Content {
		t.Fatal("prior run memory changed")
	}
}

func TestMaterializePreservesLocalEditsAndAdvancesNewTasks(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	d, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Release)
	p := filepath.Join(filepath.Dir(d.IndexPath), entryPath(b.Entries[0]))
	if err := os.WriteFile(p, []byte("local edit"), 0600); err != nil {
		t.Fatal(err)
	}
	b.TaskID = uuid.NewString()
	b.Seal()
	for i := 0; i < 3; i++ {
		b.TaskID = uuid.NewString()
		b.CapturedAt = time.Now().Add(time.Duration(i+1) * time.Second).UTC().Format(time.RFC3339Nano)
		b.Seal()
		next, err := Materialize(context.Background(), root, b)
		if err != nil {
			t.Fatalf("new task after local edit: %v", err)
		}
		next.Release()
	}
	data, _ := os.ReadFile(p)
	if string(data) != "local edit" {
		t.Fatal("user edit overwritten")
	}
}

func TestMaterializeRejectsUnsafePathsAndIdentity(t *testing.T) {
	b := memoryBundle()
	if err := Validate(b, uuid.NewString(), b.AgentID, b.TaskID); err == nil {
		t.Fatal("workspace mismatch accepted")
	}
	b.Entries[0].Content = "tampered"
	b.Seal()
	if _, err := Materialize(context.Background(), t.TempDir(), b); err == nil {
		t.Fatal("entry checksum mismatch accepted")
	}
	b = memoryBundle()
	b.Entries[0].ID = "../outside"
	b.Seal()
	if _, err := Materialize(context.Background(), t.TempDir(), b); err == nil {
		t.Fatal("unsafe ID accepted")
	}
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".agents")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := Materialize(context.Background(), root, memoryBundle()); err == nil {
		t.Fatal("symlink accepted")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatal("wrote outside workspace")
	}
}

func TestMemoryContextBudgetFailsRatherThanDroppingRules(t *testing.T) {
	b := memoryBundle()
	b.Entries[0].Content = strings.Repeat("r", MaxContentBytes)
	b.Entries[0].Checksum = Digest(b.Entries[0].Content)
	second := b.Entries[0]
	second.ID = uuid.NewString()
	b.Entries = append(b.Entries, second)
	b.Seal()
	if err := Validate(b, b.WorkspaceID, b.AgentID, b.TaskID); err == nil {
		t.Fatal("over-budget mandatory rules silently accepted")
	}
}

func TestMaterializeRejectsHardLinkedMemory(t *testing.T) {
	root := t.TempDir()
	b := memoryBundle()
	d, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Release)
	p := filepath.Join(filepath.Dir(d.IndexPath), entryPath(b.Entries[0]))
	if err := os.Link(p, filepath.Join(root, "linked.md")); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	if _, err := Materialize(context.Background(), root, b); err == nil {
		t.Fatal("hardlinked memory accepted")
	}
}

func TestTaskInstructionsExcludeStandaloneOwnerLibrary(t *testing.T) {
	b := memoryBundle()
	guidance := Instructions(b, "/authorized/task-snapshot")
	if !strings.Contains(guidance, "use only this task snapshot as Agent memory") || !strings.Contains(guidance, "do not load the standalone owner library under library/ or other tasks' snapshots") || !strings.Contains(guidance, "Index: /authorized/task-snapshot/index.md") {
		t.Fatalf("task guidance can fall through to unrelated memory: %s", guidance)
	}
}

func TestResumedInstructionsCompactUnchangedAndDeltaRevocation(t *testing.T) {
	b := memoryBundle()
	b.Entries[0].Content = strings.Repeat("Rule body content. ", 80)
	b.Entries[0].Checksum = Digest(b.Entries[0].Content)
	b.Seal()

	prior := BuildPriorDelivery(b)
	full := Instructions(b, "/authorized/run-2")

	// 1. Unchanged snapshot on resumed turn: compact reminder without re-inlining rule body.
	unchanged := ResumedInstructions(b, "/authorized/run-2", prior)
	if strings.Contains(unchanged, b.Entries[0].Content) {
		t.Fatalf("unchanged resumed turn re-inlined rule body: %s", unchanged)
	}
	if !strings.Contains(unchanged, "unchanged from previous turn") || !strings.Contains(unchanged, "/authorized/run-2/index.md") {
		t.Fatalf("unchanged resumed turn missing compaction-safe index pointer: %s", unchanged)
	}
	if len(unchanged) >= len(full)/2 {
		t.Fatalf("expected compact unchanged reminder, got %d vs full %d", len(unchanged), len(full))
	}

	// 2. Modified + added + removed entries emit explicit revocation and only changed entries.
	updated := b
	updated.TaskID = uuid.NewString()
	addedID := uuid.NewString()
	updated.Entries = []Entry{
		{ID: addedID, Kind: "rule", Title: "New Rule", Content: "Follow new checklist.", Checksum: Digest("Follow new checklist."), LoadMode: "always", Scope: "listing", Selected: true},
	}
	updated.Seal()
	delta := ResumedInstructions(updated, "/authorized/run-3", prior)
	if !strings.Contains(delta, "Removed or disabled since last turn") || !strings.Contains(delta, "Verify") {
		t.Fatalf("delta did not revoke removed rule: %s", delta)
	}
	if !strings.Contains(delta, "Follow new checklist.") {
		t.Fatalf("delta missing added rule content: %s", delta)
	}

	// 3. Empty current snapshot revokes all prior memory explicitly.
	cleared := b
	cleared.TaskID = uuid.NewString()
	cleared.Entries = nil
	cleared.Seal()
	clearedDelta := ResumedInstructions(cleared, "/authorized/run-4", prior)
	if !strings.Contains(clearedDelta, "No active Agent memory applies to this task") || strings.Contains(clearedDelta, "remain in effect") {
		t.Fatalf("empty snapshot did not cleanly revoke prior memory: %s", clearedDelta)
	}

	// 4. Nil prior falls back to full instructions.
	if got := ResumedInstructions(b, "/authorized/run-2", nil); got != full {
		t.Fatalf("nil prior did not fall back to full instructions")
	}
}

func TestResumedInstructionsDetectsExperienceSummaryOnlyEditAndCompactedPrior(t *testing.T) {
	expID := uuid.NewString()
	body := "Detailed experience body unchanged."
	b1 := Bundle{
		Format:      Format,
		AgentID:     uuid.NewString(),
		WorkspaceID: uuid.NewString(),
		TaskID:      uuid.NewString(),
		CapturedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		Entries: []Entry{
			{
				ID:       expID,
				Kind:     "experience",
				Title:    "Cache Key Tip",
				Summary:  "Old summary v1.",
				Content:  body,
				Checksum: Digest(body),
				LoadMode: "always",
				Scope:    "listing",
				Selected: true,
			},
		},
	}
	b1.Seal()

	// Simulate 15-minute compacted delivery row: entries stripped of content/summary,
	// server-side summary_checksums restored onto PriorEntry.
	compacted := b1
	compacted.Entries = []Entry{b1.Entries[0]}
	compacted.Entries[0].Content = ""
	compacted.Entries[0].Summary = ""
	prior := BuildPriorDelivery(compacted)
	prior.Entries[0].SummaryChecksum = Digest("Old summary v1.")

	// Edit ONLY the experience summary (same content, checksum, title, kind, selected).
	b2 := b1
	b2.TaskID = uuid.NewString()
	b2.Entries = []Entry{b1.Entries[0]}
	b2.Entries[0].Summary = "New summary v2 after edit."
	b2.Seal()

	delta := ResumedInstructions(b2, "/authorized/run-summary", prior)
	if !strings.Contains(delta, "New summary v2 after edit.") {
		t.Fatalf("summary-only edit was missed in resumed delta:\n%s", delta)
	}
}

func TestBundleWireDigestMatchesLegacyClientSchema(t *testing.T) {
	b := memoryBundle()
	b.Entries[1].Selected = true
	b.Seal()
	wire, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), "summary_checksum") {
		t.Fatalf("wire bundle must not include summary_checksum (breaks older clients): %s", wire)
	}

	// Simulate an already-released seeyon-agent-memory-v2 daemon that only knows
	// the original Entry/Bundle fields and re-verifies Bundle.Checksum on startup.
	type legacyEntry struct {
		ID           string `json:"id"`
		Kind         string `json:"kind"`
		Title        string `json:"title"`
		Summary      string `json:"summary"`
		Content      string `json:"content"`
		LoadMode     string `json:"load_mode"`
		Scope        string `json:"scope"`
		Selected     bool   `json:"selected"`
		RequiredRead bool   `json:"required_read,omitempty"`
		Checksum     string `json:"checksum"`
	}
	type legacyBundle struct {
		CapturedAt      string        `json:"captured_at"`
		Format          string        `json:"format"`
		AgentID         string        `json:"agent_id"`
		TaskID          string        `json:"task_id"`
		WorkspaceID     string        `json:"workspace_id"`
		Root            string        `json:"root,omitempty"`
		Entries         []legacyEntry `json:"entries"`
		Checksum        string        `json:"checksum"`
		ContentChecksum string        `json:"content_checksum,omitempty"`
		Installation    bool          `json:"installation,omitempty"`
	}
	var old legacyBundle
	if err := json.Unmarshal(wire, &old); err != nil {
		t.Fatal(err)
	}
	expected := old.Checksum
	old.Checksum = ""
	reencoded, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if got := Digest(string(reencoded)); got != expected {
		t.Fatalf("legacy client digest mismatch: got %s want %s", got, expected)
	}
}

func TestResumeAfterEditingOrRemovingOnDemandExperience(t *testing.T) {
	older := Entry{ID: "exp1", Kind: "experience", Title: "Cold-chain rebate", Content: "first policy", Checksum: Digest("first policy"), LoadMode: "on_demand"}
	retained := Entry{ID: "exp2", Kind: "experience", Title: "Other policy", Content: "other", Checksum: Digest("other"), LoadMode: "on_demand"}
	b := Bundle{Entries: []Entry{older, retained}}
	b.Seal()
	prior := BuildPriorDelivery(b)
	newer := older
	newer.Content = "updated body that must stay out of prompt"
	newer.Checksum = Digest(newer.Content)
	for _, entries := range [][]Entry{{newer, retained}, {retained}} {
		current := Bundle{Entries: entries}
		current.Seal()
		text := ResumedInstructions(current, "/task", prior)
		if !strings.Contains(text, "On-demand guidance changed") || strings.Contains(text, newer.Content) {
			t.Fatalf("resume: %s", text)
		}
	}
}

func TestLargeTaskAndPortableLibraryHaveIndependentBounds(t *testing.T) {
	b := memoryBundle()
	for len(b.Entries) < MaxIndexedTaskEntries {
		entry := b.Entries[1]
		entry.ID = uuid.NewString()
		b.Entries = append(b.Entries, entry)
	}
	b.IndexedExperiences = true
	b.Seal()
	if err := Validate(b, b.WorkspaceID, b.AgentID, b.TaskID); err != nil {
		t.Fatal(err)
	}
	tooLarge := b
	extra := b.Entries[1]
	extra.ID = uuid.NewString()
	tooLarge.Entries = append(append([]Entry(nil), b.Entries...), extra)
	tooLarge.Seal()
	if Validate(tooLarge, b.WorkspaceID, b.AgentID, b.TaskID) == nil {
		t.Fatal("too many indexed files accepted")
	}
	b.Entries = b.Entries[:MaxPortableEntries]
	b.IndexedExperiences = false
	b.Seal()
	if Validate(b, b.WorkspaceID, b.AgentID, b.TaskID) == nil {
		t.Fatal("legacy task count was relaxed")
	}
	if err := ValidateLibrary(b, b.WorkspaceID, b.AgentID, b.TaskID); err != nil {
		t.Fatal(err)
	}
	b.Installation = true
	b.Seal()
	if err := Validate(b, b.WorkspaceID, b.AgentID, b.TaskID); err != nil {
		t.Fatal(err)
	}
}
