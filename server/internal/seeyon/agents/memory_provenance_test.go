package agents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestExtractionTaskProvenanceAndManualRevision(t *testing.T) {
	f := newExtractFixture(t)
	const title = "仓储退货｜签收时限决定复核去向"
	const policy = "今后退货签收后四天内交给东仓复核，超出时限走南仓人工审批。"
	id := f.task(t, true, policy, "Policy applied.")
	cmd := f.claim(t, id)
	f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: title, Content: "An inferred broader policy", Evidence: policy, Reviewed: true}}})
	rows := f.memories(t)
	if len(rows) != 1 {
		t.Fatalf("expected owner experience, got %d", len(rows))
	}
	m := rows[0]
	if m.Title != title || m.Category != "仓储退货" || m.SourceBasis != ownerStatementBasis || m.Content != policy || m.ProjectID != f.project {
		t.Fatal("missing exact scoped source")
	}
	task := func() *agentmemory.Bundle {
		tid := f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "originator_user_id": f.a.UserID, "accountable_user_id": f.a.UserID})
		b, err := f.h.Store.MemoryDelivery(context.Background(), f.a.WorkspaceID, f.agent, f.a.UserID, f.a.UserID, tid, f.project, "chat", "", "", false)
		if err != nil || b == nil || len(b.Entries) != 1 {
			t.Fatalf("source snapshot: %v", err)
		}
		return b
	}
	original := task()
	e := original.Entries[0]
	if !strings.HasSuffix(e.Content, "\n\n"+policy) || !strings.Contains(e.Content, id) || !strings.Contains(e.Content, f.project) || e.Checksum != agentmemory.Digest(e.Content) || e.Selected || e.Summary != agentmemory.OwnerProjectPolicySummary || strings.Contains(e.Title, policy) {
		t.Fatal("incorrect task-only projection")
	}
	files, _ := agentmemory.SnapshotFiles(*original)
	if !strings.Contains(files["index.md"], title) || strings.Contains(files["index.md"], policy) {
		t.Fatal("indexed private body")
	}
	wire, err := json.Marshal(original)
	if err != nil || strings.Contains(string(wire), "source_basis") {
		t.Fatal("unexpected provenance field on v2 wire")
	}
	var replay agentmemory.Bundle
	if json.Unmarshal(wire, &replay) != nil || !replay.ValidDigest() {
		t.Fatal("old-schema digest could not be verified")
	}
	if portableMemoryEntry(m).Summary == e.Summary || portableMemoryEntry(m).Content != policy || strings.Contains(files["index.md"], id) {
		t.Fatal("scope-specific task label leaked to unscreened library")
	}
	f.fx.Cleanup(t, "DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1", f.a.WorkspaceID)
	s := &Service{Store: f.h.Store, Host: f.h}
	fileCall(t, s, f.a, "PATCH", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum, "source_basis": ownerStatementBasis}, 400, nil)
	for _, status := range []string{"disabled", "active"} {
		fileCall(t, s, f.a, "PATCH", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum, "status": status}, 200, &m)
		if m.ManuallyEdited || m.SourceBasis != ownerStatementBasis || m.Status != status {
			t.Fatal("status toggle changed policy attribution")
		}
	}
	if restored := task(); restored.Entries[0].Summary != e.Summary || restored.ContentChecksum != original.ContentChecksum {
		t.Fatal("re-enabled exact policy lost its current task authority")
	}
	var edited Memory
	fileCall(t, s, f.a, "PATCH", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum, "content": "Different user-edited rule.", "summary": agentmemory.OwnerProjectPolicySummary}, 200, &edited)
	// Retain the audit citation, never attest to later user-edited bytes.
	if edited.SourceBasis != "" || !edited.ManuallyEdited || edited.SourceEvidence != policy {
		t.Fatal("source attribution survived editing or lost its audit trail")
	}
	changed := task()
	if changed.Entries[0].Summary == e.Summary || changed.Entries[0].Content == policy || changed.ContentChecksum == original.ContentChecksum {
		t.Fatal("new turn retained old authority")
	}
}

func TestTaskProvenanceDistinguishesTestsAgentsAndUnattestedRows(t *testing.T) {
	const fact = "For this agent only, use the approved relay."
	base := Memory{ID: NewID(), AgentID: NewID(), SourceTaskID: NewID(), Title: fact, Content: fact, SourceEvidence: fact, SourceBasis: ownerStatementBasis, SourceType: "auto_extracted", Scope: "agent", Kind: "experience"}
	if e := taskMemoryEntry(base); e.Summary != agentmemory.OwnerAgentPolicySummary || e.Title == fact {
		t.Fatal("agent-level rule not scoped")
	}
	test := base
	test.SourceBasis = namedTestBasis
	test.SourceEvidence = "TestApprovedRelay passed."
	test.Content = "Go regression check TestApprovedRelay (pass)."
	test.Title = test.Content
	if e := taskMemoryEntry(test); e.Summary != agentmemory.ObservedTestOutcomeSummary || e.Title == e.Content {
		t.Fatal("test observation treated as policy")
	}
	for _, change := range []func(*Memory){func(m *Memory) { m.SourceBasis = "" }, func(m *Memory) { m.SourceType = "manual" }, func(m *Memory) { m.Scope = "listing" }, func(m *Memory) { m.ManuallyEdited = true }, func(m *Memory) { m.Content = "An unsupported paraphrase" }} {
		m := base
		change(&m)
		m.Summary = agentmemory.OwnerProjectPolicySummary
		e := taskMemoryEntry(m)
		if e.Summary == agentmemory.OwnerProjectPolicySummary || e.Summary == agentmemory.OwnerAgentPolicySummary {
			t.Fatal("unattested row gained owner provenance")
		}
	}
}

func TestWorkspaceExperienceProjectsBoundedSourceWithoutPromotingPolicy(t *testing.T) {
	m := Memory{Kind: "experience", Scope: "agent", SourceType: "workspace", Content: "private body", Title: "Repair", Summary: strings.Repeat("示", 600)}
	e := taskMemoryEntry(m)
	if !strings.HasPrefix(e.Summary, agentmemory.WorkspaceExperiencePrefix) || len([]rune(e.Summary)) != 600 || strings.Contains(e.Summary, m.Content) {
		t.Fatal("workspace projection lost its topic or size bound")
	}
	if portableMemoryEntry(m).Summary != m.Summary {
		t.Fatal("task projection altered portable entry")
	}
	m.SourceType = "manual"
	m.Summary = agentmemory.WorkspaceExperiencePrefix + agentmemory.OwnerProjectPolicySummary
	if got := taskMemoryEntry(m).Summary; strings.HasPrefix(got, agentmemory.WorkspaceExperiencePrefix) || got == agentmemory.OwnerProjectPolicySummary {
		t.Fatal("untrusted summary acquired provenance")
	}
}

func TestUploadedRetrospectiveProjectsSummaryWithoutPromotingPolicy(t *testing.T) {
	m := Memory{Kind: "experience", Scope: "agent", SourceType: "upload", LoadMode: "on_demand", Title: "Refund retry", Summary: "Duplicate callback", Content: "Original troubleshooting notes", SourceEvidence: "Verbatim source"}
	e := taskMemoryEntry(m)
	if e.Summary != agentmemory.UploadedExperiencePrefix+m.Summary || e.LoadMode != "on_demand" || !strings.HasPrefix(e.Content, m.Content) || !strings.Contains(e.Content, m.SourceEvidence) {
		t.Fatal("uploaded experience lost its on-demand summary or body")
	}
	if memoryWireEntry(m).Summary != m.Summary {
		t.Fatal("portable library carries task-only provenance")
	}
	m.SourceType = "manual"
	m.Summary = agentmemory.UploadedExperiencePrefix + "Injected label"
	if strings.HasPrefix(taskMemoryEntry(m).Summary, agentmemory.UploadedExperiencePrefix) {
		t.Fatal("manual note impersonated source document")
	}
}

func TestIndexUsesCategoryWhenFindingCopiesLongSourcePrefix(t *testing.T) {
	const finding = "验收环境所有跨租户迁移的物料在出库之前必须先核对原始交接清单和回收凭证"
	m := Memory{SourceTopic: "出库复核｜" + finding, Title: finding, Category: "出库复核", Content: finding + "，再由双人签收。", SourceEvidence: finding + "，再由双人签收。"}
	if title := taskEvidenceTitle(m, "Business policy"); title != m.Category {
		t.Fatalf("index title %q", title)
	}
}
