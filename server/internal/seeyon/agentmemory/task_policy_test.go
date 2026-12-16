package agentmemory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskOwnerPolicyIsEvidenceInANewRepository(t *testing.T) {
	for _, marker := range []string{OwnerProjectPolicySummary, OwnerAgentPolicySummary} {
		t.Run(marker, func(t *testing.T) {
			b := memoryBundle()
			e := b.Entries[1]
			e.Title = "Delivery policy"
			e.Content = "owner-provided decision"
			e.Checksum = Digest(e.Content)
			e.Summary = marker
			e.Kind = "experience"
			e.Scope = "agent"
			e.LoadMode = "on_demand"
			e.Selected = false
			b.Entries = []Entry{e}
			b.Seal()
			files, m := snapshotFiles(b, false)
			for label, text := range map[string]string{"index": files["index.md"], "cold": Instructions(b, "/current")} {
				for _, want := range []string{"current project and task type", "owner's business decision", "new repository with no local copy", "newer explicit instruction", "uncovered cases unspecified", "test outcome alone cannot establish"} {
					if !strings.Contains(text, want) {
						t.Fatalf("%s missing %q", label, want)
					}
				}
				if strings.Contains(text, e.Content) {
					t.Fatalf("%s inlined an on-demand body", label)
				}
			}
			prior := BuildPriorDelivery(b)
			unchanged := ResumedInstructions(b, "/next", prior)
			changed := b
			changed.Entries = append([]Entry(nil), b.Entries...)
			changed.Entries[0].Content = "updated decision"
			changed.Entries[0].Checksum = Digest(changed.Entries[0].Content)
			changed.Seal()
			for _, text := range []string{unchanged, ResumedInstructions(changed, "/next", prior)} {
				if !strings.Contains(text, "even without a local copy") || !strings.Contains(text, "/next/index.md") || strings.Contains(text, changed.Entries[0].Content) {
					t.Fatal("resume lost compact scoped-policy instruction")
				}
			}
			if m.Checksum != b.Checksum || m.Files["index.md"] != Digest(files["index.md"]) {
				t.Fatal("runtime manifest does not validate its generated files")
			}
		})
	}
}

func TestTaskMemoryDoesNotPromoteTechnicalOrPublicEntries(t *testing.T) {
	b := memoryBundle()
	e := b.Entries[1]
	e.Kind = "experience"
	e.Scope = "agent"
	e.Summary = ObservedTestOutcomeSummary
	b.Entries = []Entry{e}
	b.Seal()
	f, _ := snapshotFiles(b, false)
	if !strings.Contains(f["index.md"], "only what that check demonstrated") || strings.Contains(f["index.md"], "owner's business decision") {
		t.Fatal("test evidence was elevated to policy")
	}
	e.Scope = "listing"
	e.Summary = OwnerProjectPolicySummary
	b.Entries = []Entry{e}
	b.Seal()
	f, _ = snapshotFiles(b, false)
	if strings.Contains(f["index.md"], "owner's business decision") {
		t.Fatal("listing impersonated the owner's policy guidance")
	}
}

func TestPolicyRendererPreservesPortableBytesAndRecoversPriorTaskManifest(t *testing.T) {
	b := memoryBundle()
	e := b.Entries[1]
	e.Kind = "experience"
	e.Scope = "agent"
	e.Summary = OwnerProjectPolicySummary
	e.LoadMode = "on_demand"
	e.Selected = false
	b.Entries = []Entry{e}
	b.Seal()
	path := entryPath(e)
	// Frozen registration payloads can predate the Installation flag.
	legacyFiles, legacyManifest := SnapshotFiles(b)
	legacy := "# Agent memory\n\nThis is the authorized memory snapshot for this task. Apply relevant experience only after checking current project facts. Workspace and user instructions still apply.\n\n" + fmt.Sprintf("- %s (experience, agent): `%s`\n  %s\n", e.Title, path, e.Summary)
	if legacyFiles["index.md"] != legacy || legacyManifest.Files["index.md"] != Digest(legacy) {
		t.Fatal("legacy receipt changed")
	}
	for _, install := range []bool{false, true} {
		copy := b
		copy.Installation = install
		copy.Seal()
		library := !install
		files, manifest := snapshotFiles(copy, library)
		header := "# Agent memory library\n\nThis is the last explicitly synchronized owner library, not a task-specific selection. Check each entry's project and task-type restrictions before using it. Rules marked always apply when their scope matches; load other guidance only when relevant. Offline files are not proof of current platform state. Workspace and user instructions still apply.\n\n"
		if install {
			header = "# Installed agent memory\n\nThis is the initial memory from installation. Check each entry's project and task-type restrictions before using it. Rules marked always apply when their scope matches; load other guidance only when relevant. Offline files are not proof of current platform state. Workspace and user instructions still apply.\n\n"
		}
		want := header + fmt.Sprintf("- %s (experience, agent; load: on_demand): `%s`\n  %s\n", e.Title, path, e.Summary)
		if files["index.md"] != want || manifest.Files["index.md"] != Digest(want) {
			t.Fatalf("portable index bytes changed (install=%v)", install)
		}
	}
	root := t.TempDir()
	oldRoot := filepath.Join(root, filepath.FromSlash(memoryRoot), b.AgentID, "runs", b.TaskID)
	raw, _ := json.MarshalIndent(legacyManifest, "", "  ")
	legacyFiles["manifest.json"] = string(raw)
	for rel, body := range legacyFiles {
		dest := filepath.Join(oldRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	first, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	first.Release()
	recovered, err := Materialize(context.Background(), root, b)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Release()
	previous, err := os.ReadFile(filepath.Join(oldRoot, "index.md"))
	if err != nil || string(previous) != legacy {
		t.Fatal("previous snapshot overwritten")
	}
	actual, err := os.ReadFile(recovered.IndexPath)
	if err != nil || !strings.Contains(string(actual), "owner's business decision") || recovered.IndexPath != first.IndexPath {
		t.Fatal("upgraded task generation was not recoverable")
	}
}

func TestWorkspaceExperienceApplicabilityOnlyInTaskContext(t *testing.T) {
	b := memoryBundle()
	e := b.Entries[1]
	e.Scope = "agent"
	e.Kind = "experience"
	e.LoadMode = "on_demand"
	e.Selected = false
	e.Summary = WorkspaceExperiencePrefix + "Prior work on a similar process"
	b.Entries = []Entry{e}
	b.Seal()
	cold := Instructions(b, "/run")
	files, _ := snapshotFiles(b, false)
	for _, text := range []string{cold, files["index.md"]} {
		if !strings.Contains(text, "independent facts") || !strings.Contains(text, "unverified") || strings.Contains(text, e.Content) {
			t.Fatal("missing scope safeguards or on-demand body was inlined")
		}
	}
	if !strings.Contains(ResumedInstructions(b, "/next", BuildPriorDelivery(b)), workspaceFitReminder) {
		t.Fatal("resume lost applicability check")
	}
	portable, _ := SnapshotFiles(b)
	library, _ := snapshotFiles(b, true)
	if strings.Contains(portable["index.md"], workspaceFitInstructions) || strings.Contains(library["index.md"], workspaceFitInstructions) {
		t.Fatal("task guidance leaked into portable output")
	}
	e.Scope = "listing"
	b.Entries = []Entry{e}
	if taskMemoryUse(b, false) != "" {
		t.Fatal("public entry impersonated private workspace experience")
	}
}
