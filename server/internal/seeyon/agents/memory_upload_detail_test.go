package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestDetailedArchiveReviewAfterSwitchToPi(t *testing.T) {
	f := mergeFixture(t)
	ctx := context.Background()
	const first = "Cold storage uses the north loading bay for overnight returns."
	const second = "Reject a missing container seal during unloading before accepting the shipment."
	in := uploadInput{agent: f.agent, request: NewID(), filename: "retrospective.zip", raw: uploadZIP(t, []uploadFixture{{reviewPath, first + "\n" + second}})}
	submit := func() db.SeeyonMemoryUploadInfo {
		t.Helper()
		rows, e := f.h.Store.enqueueUpload(ctx, f.a, in)
		if e != nil || len(rows) != 1 {
			t.Fatal(e, len(rows))
		}
		return rows[0]
	}
	finish := func(j db.SeeyonMemoryUploadInfo, runtime string, detailed bool, cs ...protocol.MemoryExtractionCandidate) {
		t.Helper()
		c, e := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, runtime, f.daemon, j.ID, true)
		if e != nil || c.ArchiveDelta != nil {
			t.Fatal("expected full review", e)
		}
		coverage := testReviewed(t, c)
		coverage.Detailed = detailed
		if e = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, runtime, f.daemon, j.ID, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, ArchiveCoverage: coverage, SourceSpans: detailed, Candidates: cs}, true); e != nil {
			t.Fatal(e)
		}
	}
	original := submit()
	finish(original, f.rt, false, rule(first))
	prior := f.memories(t)[0]
	originalRequest := in.request
	in.request = NewID()
	if j := submit(); j.ID != original.ID || j.Status != "completed" {
		t.Fatal("old runtime repeated its own completed review")
	}
	pi := f.fx.Runtime(t, "Pi for document review", testutil.Cols{
		"provider": "pi", "runtime_mode": "local", "daemon_id": f.daemon, "status": "online",
	})
	t.Cleanup(func() {
		f.fx.Exec(t, `UPDATE agent SET runtime_id=$2,model='' WHERE id=$1`, f.agent, f.rt)
	})
	f.fx.Exec(t, `UPDATE agent_runtime SET last_seen_at=now(),metadata=(SELECT jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-detail-review-v1"]'::jsonb) FROM agent_runtime WHERE id=$2) WHERE id=$1`, pi, f.rt)
	f.fx.Exec(t, `UPDATE agent SET runtime_id=$2,model='seeyon-v8-pro/deepseek-v4-pro' WHERE id=$1`, f.agent, pi)
	in.request = originalRequest
	if submit().ID != original.ID {
		t.Fatal("original request lost idempotency after upgrade")
	}
	in.request = NewID()
	repair := submit()
	in.request = NewID()
	if repair.ID == original.ID || repair.Status != "queued" || submit().ID != repair.ID {
		t.Fatal("expected one shared repair job")
	}
	if _, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, repair.ID, true); err == nil {
		t.Fatal("former Codex runtime could claim the Pi repair")
	}
	finish(repair, pi, true, rule(first), rule(second))
	in.request = NewID()
	if j := submit(); j.ID != repair.ID || j.Status != "completed" || len(j.ResultIds) != 2 {
		t.Fatal("detailed receipt not retained", j.Status, len(j.ResultIds))
	}
	for _, m := range f.memories(t) {
		if m.ID == prior.ID {
			if m.Checksum != prior.Checksum {
				t.Fatal("same archive repair changed an existing upload card")
			}
			return
		}
	}
	t.Fatal("same archive repair removed an existing upload card")
}

func TestOnlyPrivateUneditedUploadDeliversVerifiedSourceExcerpt(t *testing.T) {
	const quote = "The offline route uses the blue receipt; before settlement confirm the seal."
	m := Memory{Kind: "experience", Scope: "agent", SourceType: "upload", LoadMode: "on_demand", Content: "Check the receipt.", SourceEvidence: quote}
	e := taskMemoryEntry(m)
	if !strings.Contains(e.Content, quote) || e.Checksum != agentmemory.Digest(e.Content) {
		t.Fatal("private task did not receive its quotation")
	}
	for _, change := range []func(*Memory){
		func(m *Memory) { m.ManuallyEdited = true },
		func(m *Memory) { m.Scope = "listing" },
		func(m *Memory) { m.SourceType = "workspace" },
		func(m *Memory) { m.LoadMode = "always" },
		func(m *Memory) { m.SourceEvidence = "\x00" + quote },
		func(m *Memory) { m.Content = strings.Repeat("x", agentmemory.MaxContentBytes) },
	} {
		other := m
		change(&other)
		if got := taskMemoryEntry(other); got.Content != other.Content {
			t.Fatal("unexpected projection of original quote")
		}
	}
}

func TestDetailedFindingsActivateBeyond100AndHistoricalSearchableRemainsEditable(t *testing.T) {
	f := mergeFixture(t)
	rows := make([]Memory, 100)
	for i := range rows {
		rows[i] = Memory{ID: NewID(), Scope: "agent", Status: "active"}
	}
	m := Memory{ID: NewID(), Kind: "experience", Scope: "agent", LoadMode: "on_demand", Status: "pending", SourceType: "upload"}
	rows = append(rows, m)
	writes := []uploadChange{{action: "created", m: m}}
	counts := uploadDeltaCounts{}
	activateNewUploads(rows, writes, true, &counts)
	if counts.Searchable != 0 || counts.PendingActivation != 0 || writes[0].m.Status != "active" || rows[len(rows)-1].Checksum != memoryChecksum(writes[0].m) {
		t.Fatal(counts, writes[0].m.Status)
	}
	const body = "Before dispatching in cold conditions calibrate the return sensor."
	j := f.revision(t, body, rule(body))
	entries := f.entries(t)
	entry := entries[body]
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum, "status": "searchable"}, 200, &entry)
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum, "content": "The owner's adjusted instructions."}, 200, &entry)
	// Search-only hints are optional on a clean legacy runtime. Once a private
	// task is captured, the existing continuation guard still applies.
	if required, err := f.h.Store.MemoryRuntimeRequired(context.Background(), f.a.WorkspaceID, f.agent, LegacyMemoryClaim{IncludePrivate: true}); err != nil || required {
		t.Fatal("search-only notebook blocked a clean legacy client", err)
	}
	if entry.Status != "searchable" || !entry.ManuallyEdited || j.Status != "completed" {
		t.Fatal(j.Status, entry.Status)
	}
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum, "status": "disabled"}, 200, &entry)
	fileCall(t, f.service, f.a, "POST", "/memory", memoryInput{AgentID: f.agent, Kind: "experience", Title: "Manual", Content: body, Status: "searchable"}, 400, nil)
}

func TestDetailedSingleDocumentNegotiationAndEvidence(t *testing.T) {
	f := mergeFixture(t)
	ctx := context.Background()
	var body strings.Builder
	var findings []protocol.MemoryExtractionCandidate
	for i := 1; i <= 16; i++ {
		line := fmt.Sprintf("In scenario %d, verify the recorded receipt before closing the dispatch.", i)
		body.WriteString(line + "\n")
		c := rule(line)
		c.SourcePath = ""
		findings = append(findings, c)
	}
	submit := func(name string) *protocol.MemoryExtractionCommand {
		t.Helper()
		in := uploadInput{agent: f.agent, request: NewID(), filename: name, raw: []byte(body.String()), content: body.String()}
		jobs, e := f.h.Store.enqueueUpload(ctx, f.a, in)
		if e != nil {
			t.Fatal(e)
		}
		cmd, e := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobs[0].ID, true)
		if e != nil {
			t.Fatal(e)
		}
		return cmd
	}
	report := func(c *protocol.MemoryExtractionCommand, findings []protocol.MemoryExtractionCandidate) error {
		return f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, c.ID, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, DocumentReviewed: true, Candidates: findings}, true)
	}
	old := submit("old.md")
	if old.DocumentName != "" || report(old, findings) == nil {
		t.Fatal("old plain protocol upgraded without negotiated support")
	}
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-detail-review-v1"]'::jsonb) WHERE id=$1`, f.rt)
	cmd := submit("review.txt")
	if cmd.DocumentName != "review.txt" || cmd.Archive != nil || cmd.ArchiveReviewSeconds <= 0 || cmd.ArchiveResultLimit < 16 {
		t.Fatal("document mode not negotiated")
	}
	if e := report(cmd, findings); e != nil {
		t.Fatal(e)
	}
	if len(f.entries(t)) != 16 {
		t.Fatal("lost independent text findings", len(f.entries(t)))
	}
	for i, code := range []string{"memory_library_limit_exceeded", "memory_storage_budget_exceeded"} {
		name := fmt.Sprintf("over-budget-%d.markdown", i+1)
		cmd = submit(name)
		if cmd.DocumentName != name {
			t.Fatalf("markdown document mode not negotiated: %+v", cmd)
		}
		if e := f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, cmd.ID, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, ErrorCode: code}, true); e != nil {
			t.Fatalf("expected plain detailed limit report %s to be accepted: %v", code, e)
		}
		info, e := db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: cmd.ID})
		if e != nil || info.Status != "failed" || info.ErrorCode != code {
			t.Fatalf("unexpected status after %s: %+v err=%v", code, info, e)
		}
	}
	if e := f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, old.ID, protocol.MemoryExtractionReport{ClaimToken: old.ClaimToken, ErrorCode: "memory_library_limit_exceeded"}, true); e == nil {
		t.Fatal("non-detailed plain upload accepted archive budget failure code")
	}
}

// An existing notebook can approach the old storage ceiling before the owner
// supplements a dense archive. The task protocol still has its separate cap.
func TestDetailedLibraryKeepsMoreThanLegacyStorageCapacity(t *testing.T) {
	rows := make([]Memory, 0, 600)
	for i := 0; i < 600; i++ {
		m := Memory{ID: NewID(), Kind: "experience", Scope: "agent", Status: "searchable", LoadMode: "on_demand", SourceType: "upload", Content: "Check the receiving seal."}
		if i < 100 {
			m.Status = "active"
		}
		rows = append(rows, m)
	}
	if err := checkPrivateLibraryBudget(rows); err != nil {
		t.Fatal(err)
	}
	if agentmemory.MaxEntries >= len(rows) {
		t.Fatal("storage growth must not increase the task wire budget")
	}
}

func TestCrossZIPPartialUpdatePreservesVerifiedFileAndTotalResultFiles(t *testing.T) {
	f := mergeFixture(t)
	ctx := context.Background()
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-detail-review-v1"]'::jsonb) WHERE id=$1`, f.rt)

	const a1 = "审批超过 5000 元必须经财务总监复核。"
	const b1 = "导出超时上限为 30 秒，超时后必须分段重跑。"
	const a2 = "审批超过 8000 元必须经财务总监复核。"
	const b2 = "导出超时上限为 60 秒，超时后必须分段重跑。"
	v1DocA := "# 审批规则\n" + a1 + "\n"
	v1DocB := "# 导出规则\n" + b1 + "\n"
	v2DocA := "# 审批规则\n" + a2 + "\n"
	v2DocB := "# 导出规则\n" + b2 + "\n"
	unchanged := []uploadFixture{
		{"handbook/c1.md", "# 目录说明\n静态归档目录一仅用于核对，不随版本变更。\n"},
		{"handbook/c2.md", "# 环境清单\n静态归档目录二仅用于核对，不随版本变更。\n"},
		{"handbook/c3.md", "# 角色说明\n静态归档目录三仅用于核对，不随版本变更。\n"},
	}

	cand := func(path, title, quote string) protocol.MemoryExtractionCandidate {
		return protocol.MemoryExtractionCandidate{
			Title: title, Summary: title, Content: quote, Evidence: quote, SourcePath: path, Reviewed: true,
		}
	}

	// Upload & complete ZIP v1.
	rows, err := f.h.Store.enqueueUpload(ctx, f.a, uploadInput{
		agent: f.agent, request: NewID(), filename: "handbook-v1.zip",
		raw: uploadZIP(t, append([]uploadFixture{{"handbook/a.md", v1DocA}, {"handbook/b.md", v1DocB}}, unchanged...)),
	})
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	v1Job := rows[0]
	cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, v1Job.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	cov1 := testReviewed(t, cmd)
	cov1.Detailed = true
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, v1Job.ID, protocol.MemoryExtractionReport{
		ClaimToken: cmd.ClaimToken, ArchiveCoverage: cov1, SourceSpans: true,
		Candidates: []protocol.MemoryExtractionCandidate{cand("handbook/a.md", "审批阈值", a1), cand("handbook/b.md", "导出超时", b1)},
	}, true); err != nil {
		t.Fatal(err)
	}

	// Upload ZIP v2 where both a.md and b.md changed (c1-c3 unchanged so renamed ZIP keeps lineage).
	rows, err = f.h.Store.enqueueUpload(ctx, f.a, uploadInput{
		agent: f.agent, request: NewID(), filename: "handbook-v2.zip",
		raw: uploadZIP(t, append([]uploadFixture{{"handbook/a.md", v2DocA}, {"handbook/b.md", v2DocB}}, unchanged...)),
	})
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	v2Job := rows[0]

	// Round 1: a.md verified, b.md still pending. Must save a.md without unresolved_update and keep lineage on v1.
	cmd, err = f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, v2Job.ID, true)
	if err != nil || cmd.ArchiveDelta == nil || !slices.Equal(cmd.ArchiveDelta.Paths, []string{"handbook/a.md", "handbook/b.md"}) {
		t.Fatalf("expected delta for handbook/a.md and handbook/b.md, got delta=%+v err=%v", cmd.ArchiveDelta, err)
	}
	f.fx.Exec(t, "UPDATE seeyon_memory_upload SET attempts=$2 WHERE id=$1", v2Job.ID, maxExtractionAttempts)
	pendingB := cmd.ArchiveDelta.Ranges["handbook/b.md"]
	if len(pendingB) == 0 {
		pendingB = []protocol.MemoryArchiveRange{{Start: 0, End: int64(len(v2DocB))}}
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, v2Job.ID, protocol.MemoryExtractionReport{
		ClaimToken:    cmd.ClaimToken,
		QuotaDeferred: true,
		SourceSpans:   true,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{
			Reviewed: []string{"handbook/a.md"},
			Pending:  map[string][]protocol.MemoryArchiveRange{"handbook/b.md": pendingB},
		},
		Candidates: []protocol.MemoryExtractionCandidate{cand("handbook/a.md", "审批阈值", a2)},
	}, true); err != nil {
		t.Fatal(err)
	}
	info, err := db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: v2Job.ID})
	if err != nil || info.Status != "queued" || info.ErrorCode != "" {
		t.Fatalf("round 1 should queue remaining work without unresolved_update, got status=%s errCode=%s err=%v", info.Status, info.ErrorCode, err)
	}
	entries := f.entries(t)
	if entries[a2].ID == "" || entries[b1].ID == "" {
		t.Fatalf("expected handbook/a.md updated and handbook/b.md retained before resume, got keys=%v", entries)
	}
	head, err := db.New(f.h.Store.Pool).SeeyonUploadSource(ctx, db.SeeyonUploadSourceParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, SourceKey: "handbook-v1.zip"})
	if err != nil || head.HeadJob != v1Job.ID {
		t.Fatalf("lineage head advanced prematurely before b.md finished: head=%+v err=%v", head, err)
	}

	// Round 2: claim must scope to b.md only; finishing advances lineage and reports 2 files with results.
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET available_at=now()-interval '1 second' WHERE id=$1`, v2Job.ID)
	cmd, err = f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, v2Job.ID, true)
	if err != nil {
		t.Fatalf("resume claim failed: %v", err)
	}
	if cmd.ArchiveDelta == nil || !slices.Equal(cmd.ArchiveDelta.Paths, []string{"handbook/b.md"}) {
		t.Fatalf("resume claim should only send handbook/b.md, got delta=%+v", cmd.ArchiveDelta)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, v2Job.ID, protocol.MemoryExtractionReport{
		ClaimToken:      cmd.ClaimToken,
		SourceSpans:     true,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{Reviewed: []string{"handbook/b.md"}},
		Candidates:      []protocol.MemoryExtractionCandidate{cand("handbook/b.md", "导出超时", b2)},
	}, true); err != nil {
		t.Fatal(err)
	}
	info, err = db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: v2Job.ID})
	if err != nil || info.Status != "completed" {
		t.Fatalf("expected completed after round 2, got %+v err=%v", info, err)
	}
	var cov coverageCounts
	if err = json.Unmarshal(info.CoverageCounts, &cov); err != nil {
		t.Fatal(err)
	}
	if cov.Total != 2 || cov.Reviewed != 2 || cov.Skipped != 0 || cov.WithResults != 2 || cov.Resume != nil || cov.ResultPaths != nil {
		t.Fatalf("expected cumulative coverage with 2 files having results, got %+v", cov)
	}
	entries = f.entries(t)
	if entries[a2].ID == "" || entries[b2].ID == "" {
		t.Fatalf("expected both a2 and b2 saved after resume, got %v", entries)
	}
	head, err = db.New(f.h.Store.Pool).SeeyonUploadSource(ctx, db.SeeyonUploadSourceParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, SourceKey: "handbook-v1.zip"})
	if err != nil || head.HeadJob != v2Job.ID {
		t.Fatalf("lineage head did not advance after all files verified: head=%+v err=%v", head, err)
	}
}

func TestDeleteOneExperienceDoesNotSkipSiblingInSameFileOnSupplement(t *testing.T) {
	f := mergeFixture(t)
	ctx := context.Background()
	const first = "First independent policy: confirm tenant isolation before exporting audit logs."
	const second = "Second independent policy: rotate the staging cache key after schema cutover."
	raw := uploadZIP(t, []uploadFixture{{reviewPath, "# Policies\n" + first + "\n" + second + "\n"}})

	// Initial legacy/non-detailed run extracts only the first policy.
	rows, err := f.h.Store.enqueueUpload(ctx, f.a, uploadInput{agent: f.agent, request: NewID(), filename: "policies.zip", raw: raw})
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rows[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rows[0].ID, protocol.MemoryExtractionReport{
		ClaimToken: cmd.ClaimToken, ArchiveCoverage: testReviewed(t, cmd), Candidates: []protocol.MemoryExtractionCandidate{rule(first)},
	}, true); err != nil {
		t.Fatal(err)
	}
	cardA := f.entries(t)[first]
	if cardA.ID == "" {
		t.Fatal("missing initial card A")
	}

	// Delete card A (clears source_evidence while preserving upload_anchor).
	fileCall(t, f.service, f.a, "DELETE", "/memory/"+cardA.ID, map[string]string{"checksum": cardA.Checksum}, 200, nil)

	// Enable detailed review and re-upload original ZIP (plan.Supplement=true).
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-detail-review-v1"]'::jsonb) WHERE id=$1`, f.rt)
	rows, err = f.h.Store.enqueueUpload(ctx, f.a, uploadInput{agent: f.agent, request: NewID(), filename: "policies.zip", raw: raw})
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	cmd, err = f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rows[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	cov := testReviewed(t, cmd)
	cov.Detailed = true
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rows[0].ID, protocol.MemoryExtractionReport{
		ClaimToken: cmd.ClaimToken, ArchiveCoverage: cov, SourceSpans: true,
		Candidates: []protocol.MemoryExtractionCandidate{rule(first), rule(second)},
	}, true); err != nil {
		t.Fatal(err)
	}

	entries := f.entries(t)
	if _, resurrected := entries[first]; resurrected {
		t.Fatal("deleted card A was resurrected")
	}
	if entries[second].ID == "" {
		t.Fatalf("independent sibling card B in the same file was skipped after deleting A: %+v", entries)
	}
}

func TestToggleUploadMemoryStatusPreservesSourceExcerptAndSearchableRestore(t *testing.T) {
	f := mergeFixture(t)
	const quote = "Before cutover verify every concurrent index build is valid in pg_index."
	_ = f.revision(t, quote, rule(quote))
	entry := f.entries(t)[quote]
	if entry.ID == "" || entry.ManuallyEdited {
		t.Fatalf("unexpected initial entry: %+v", entry)
	}

	// Switch active -> disabled -> active without changing content: must keep ManuallyEdited=false and verified excerpt.
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum, "status": "disabled"}, 200, &entry)
	if entry.Status != "disabled" || entry.ManuallyEdited || entry.RestoreStatus != "" || entry.SourceEvidence != quote {
		t.Fatalf("disable altered provenance: %+v", entry)
	}
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum, "status": "active"}, 200, &entry)
	if entry.Status != "active" || entry.ManuallyEdited || entry.SourceType != "upload" || entry.SourceEvidence != quote {
		t.Fatalf("re-enable altered provenance: %+v", entry)
	}
	delivered := taskMemoryEntry(entry)
	if !strings.Contains(delivered.Content, quote) {
		t.Fatalf("verified source excerpt lost after disable/re-enable: %q", delivered.Content)
	}

	// Switch active -> searchable -> disabled -> searchable: preserves RestoreStatus and restores searchable without editing provenance.
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum, "status": "searchable"}, 200, &entry)
	if entry.Status != "searchable" || entry.ManuallyEdited {
		t.Fatalf("searchable transition failed: %+v", entry)
	}
	var disabled Memory
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum, "status": "disabled"}, 200, &disabled)
	if disabled.Status != "disabled" || disabled.RestoreStatus != "searchable" || disabled.ManuallyEdited {
		t.Fatalf("disabling searchable card should record restore_status=searchable: %+v", disabled)
	}
	var restored Memory
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+disabled.ID, map[string]string{"checksum": disabled.Checksum, "status": "searchable"}, 200, &restored)
	if restored.Status != "searchable" || restored.RestoreStatus != "" || restored.ManuallyEdited || restored.SourceEvidence != quote {
		t.Fatalf("restoring searchable card failed: %+v", restored)
	}
	if !strings.Contains(taskMemoryEntry(restored).Content, quote) {
		t.Fatal("verified source excerpt lost after searchable restore")
	}
}

func TestResumeUploadUsesPendingScopeForDuplicateQuotesInSameFile(t *testing.T) {
	f := mergeFixture(t)
	ctx := context.Background()
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-detail-review-v1"]'::jsonb) WHERE id=$1`, f.rt)

	const sharedQuote = "审批单超过 5000 元时必须由财务负责人二次复核。"
	spring := "# 春季活动\n" + sharedQuote + "\n\n"
	autumn := "# 秋季活动\n" + sharedQuote + "\n"
	doc := spring + autumn
	rows, err := f.h.Store.enqueueUpload(ctx, f.a, uploadInput{
		agent: f.agent, request: NewID(), filename: "campaigns.zip",
		raw: uploadZIP(t, []uploadFixture{{"campaigns.md", doc}}),
	})
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	jobID := rows[0].ID

	// Round 1: review Spring section, defer Autumn section.
	cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobID, protocol.MemoryExtractionReport{
		ClaimToken:  cmd.ClaimToken,
		SourceSpans: true,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{
			Pending: map[string][]protocol.MemoryArchiveRange{"campaigns.md": {{Start: int64(len(spring)), End: int64(len(doc))}}},
		},
		Candidates: []protocol.MemoryExtractionCandidate{{
			Title: "春季活动审批规则", Summary: "春季活动", Content: "春季活动：" + sharedQuote, Evidence: sharedQuote, SourcePath: "campaigns.md", Reviewed: true,
		}},
	}, true); err != nil {
		t.Fatal(err)
	}
	info, err := db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: jobID})
	if err != nil || info.Status != "queued" || info.ErrorCode != "" {
		t.Fatalf("round 1 failed with duplicate quote across sections: %+v err=%v", info, err)
	}

	// Round 2: resume Autumn section — must locate uniquely within pending range without unresolved_update.
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET available_at=now()-interval '1 second' WHERE id=$1`, jobID)
	cmd, err = f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobID, protocol.MemoryExtractionReport{
		ClaimToken:      cmd.ClaimToken,
		SourceSpans:     true,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{Reviewed: []string{"campaigns.md"}},
		Candidates: []protocol.MemoryExtractionCandidate{{
			Title: "秋季活动审批规则", Summary: "秋季活动", Content: "秋季活动：" + sharedQuote, Evidence: sharedQuote, SourcePath: "campaigns.md", Reviewed: true,
		}},
	}, true); err != nil {
		t.Fatal(err)
	}
	info, err = db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: jobID})
	if err != nil || info.Status != "completed" || info.ErrorCode != "" {
		t.Fatalf("round 2 resume failed on duplicate quote in same file: %+v err=%v", info, err)
	}
	if got := len(f.memories(t)); got != 2 {
		t.Fatalf("expected 2 independent cards across Spring and Autumn sections, got %d", got)
	}
}

func TestZIPUpdatePreservesDisabledSearchableRestoreStatus(t *testing.T) {
	f := mergeFixture(t)
	ctx := context.Background()
	const v1 = "审批超时上限为 30 分钟，超时自动提醒。"
	const v2 = "审批超时上限为 45 分钟，超时自动提醒。"

	_ = f.revision(t, v1, rule(v1))
	entry := f.entries(t)[v1]
	if entry.ID == "" {
		t.Fatal("missing initial entry")
	}

	// Move card to searchable, then disable it (sets restore_status=searchable).
	var searchable Memory
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+entry.ID, map[string]string{"checksum": entry.Checksum, "status": "searchable"}, 200, &searchable)
	var disabled Memory
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+searchable.ID, map[string]string{"checksum": searchable.Checksum, "status": "disabled"}, 200, &disabled)
	if disabled.Status != "disabled" || disabled.RestoreStatus != "searchable" {
		t.Fatalf("expected disabled with restore_status=searchable, got %+v", disabled)
	}

	// Update the same card via ZIP v2: must remain disabled AND keep restore_status=searchable.
	j := f.revision(t, v2, rule(v2))
	if j.Status != "completed" {
		t.Fatalf("ZIP v2 update failed: %+v", j)
	}
	updated := f.entries(t)[v2]
	if updated.ID != entry.ID || updated.Status != "disabled" || updated.RestoreStatus != "searchable" {
		t.Fatalf("ZIP update lost disabled/restore_status: %+v", updated)
	}

	// Re-enable restores searchable without consuming active slots.
	var restored Memory
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+updated.ID, map[string]string{"checksum": updated.Checksum, "status": "searchable"}, 200, &restored)
	if restored.Status != "searchable" || restored.RestoreStatus != "" || restored.ManuallyEdited {
		t.Fatalf("expected restored searchable card, got %+v", restored)
	}
	_ = ctx
}

func TestReportUploadExtractionNilCoverageAndRetryAfterDelay(t *testing.T) {
	f := mergeFixture(t)
	ctx := context.Background()
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-detail-review-v1"]'::jsonb) WHERE id=$1`, f.rt)

	const quote1 = "首批章节已验证通过的经验引文应当在限流延后期间保留。"
	const quote2 = "待续审章节在缺少核验回执时必须标为 incomplete_coverage 且不发生 panic。"
	first := "# 第一章\n" + quote1 + "\n\n"
	second := "# 第二章\n" + quote2 + "\n"
	doc := first + second

	// 1. Initial archive upload reporting nil ArchiveCoverage marks incomplete_coverage without panicking.
	rowsInit, err := f.h.Store.enqueueUpload(ctx, f.a, uploadInput{
		agent: f.agent, request: NewID(), filename: "nil-initial.zip",
		raw: uploadZIP(t, []uploadFixture{{"guide.md", doc}}),
	})
	if err != nil || len(rowsInit) != 1 {
		t.Fatal(err, len(rowsInit))
	}
	cmdInit, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rowsInit[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rowsInit[0].ID, protocol.MemoryExtractionReport{
		ClaimToken: cmdInit.ClaimToken,
		Candidates: []protocol.MemoryExtractionCandidate{{
			Title: "第一章经验", Summary: "第一章", Content: quote1, Evidence: quote1, SourcePath: "guide.md", Reviewed: true,
		}},
	}, true); err != nil {
		t.Fatalf("nil ArchiveCoverage on initial upload returned unexpected error: %v", err)
	}
	infoInit, err := db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: rowsInit[0].ID})
	if err != nil || infoInit.Status != "failed" || infoInit.ErrorCode != "incomplete_coverage" {
		t.Fatalf("expected failed/incomplete_coverage on nil ArchiveCoverage, got %+v err=%v", infoInit, err)
	}

	// 2. Partial upload with RetryAfterSeconds=120 delays available_at by ~120s, and a subsequent nil ArchiveCoverage report marks incomplete_coverage while preserving saved results.
	rows, err := f.h.Store.enqueueUpload(ctx, f.a, uploadInput{
		agent: f.agent, request: NewID(), filename: "nil-resume.zip",
		raw: uploadZIP(t, []uploadFixture{{"guide.md", doc}}),
	})
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	jobID := rows[0].ID
	cmd1, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobID, protocol.MemoryExtractionReport{
		ClaimToken:        cmd1.ClaimToken,
		SourceSpans:       true,
		RetryAfterSeconds: 120,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{
			Pending: map[string][]protocol.MemoryArchiveRange{"guide.md": {{Start: int64(len(first)), End: int64(len(doc))}}},
		},
		Candidates: []protocol.MemoryExtractionCandidate{{
			Title: "第一章经验", Summary: "第一章", Content: quote1, Evidence: quote1, SourcePath: "guide.md", Reviewed: true,
		}},
	}, true); err != nil {
		t.Fatal(err)
	}
	var delaySeconds float64
	if err = f.h.Store.Pool.QueryRow(ctx, `SELECT extract(epoch from (available_at - clock_timestamp())) FROM seeyon_memory_upload WHERE id=$1`, jobID).Scan(&delaySeconds); err != nil {
		t.Fatal(err)
	}
	if delaySeconds < 110 || delaySeconds > 130 {
		t.Fatalf("expected available_at delayed by Retry-After (~120s), got %.2fs", delaySeconds)
	}
	if got := len(f.memories(t)); got != 1 {
		t.Fatalf("expected 1 saved card from batch 1, got %d", got)
	}

	// Advance available_at so Round 2 can claim, then report nil ArchiveCoverage.
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET available_at=now()-interval '1 second' WHERE id=$1`, jobID)
	cmd2, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobID, protocol.MemoryExtractionReport{
		ClaimToken:  cmd2.ClaimToken,
		SourceSpans: true,
		Candidates: []protocol.MemoryExtractionCandidate{{
			Title: "第二章经验", Summary: "第二章", Content: quote2, Evidence: quote2, SourcePath: "guide.md", Reviewed: true,
		}},
	}, true); err != nil {
		t.Fatalf("nil ArchiveCoverage on resumed upload returned unexpected error: %v", err)
	}
	info2, err := db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: jobID})
	if err != nil || info2.Status != "failed" || info2.ErrorCode != "incomplete_coverage" || len(info2.ResultIds) != 1 {
		t.Fatalf("expected failed/incomplete_coverage preserving prior ResultIds, got %+v err=%v", info2, err)
	}
	if got := len(f.memories(t)); got != 1 {
		t.Fatalf("expected prior saved card to remain intact, got %d", got)
	}
}

func TestSameRoundDuplicateQuoteAcrossSectionsSavesAllAndUpdatesSingleSectionCleanly(t *testing.T) {
	f := mergeFixture(t)
	ctx := context.Background()
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-detail-review-v1"]'::jsonb) WHERE id=$1`, f.rt)

	const sharedQuote = "审批单超过 5000 元时必须由财务负责人二次复核。"
	const updatedAutumnQuote = "审批单超过 8000 元时必须由财务负责人二次复核。"
	const independentQuote = "上线前必须完成灰度流量演练并登记回滚责任人。"

	springPrefix := "# 春季活动\n"
	autumnPrefix := "\n\n# 秋季活动\n"
	generalPrefix := "\n\n# 通用发布规范\n"
	v1Doc := springPrefix + sharedQuote + autumnPrefix + sharedQuote + generalPrefix + independentQuote + "\n"

	springStart := int64(len(springPrefix))
	springRange := &protocol.MemoryArchiveRange{Start: springStart, End: springStart + int64(len(sharedQuote))}
	autumnStart := int64(len(springPrefix + sharedQuote + autumnPrefix))
	autumnRange := &protocol.MemoryArchiveRange{Start: autumnStart, End: autumnStart + int64(len(sharedQuote))}
	generalStart := int64(len(springPrefix + sharedQuote + autumnPrefix + sharedQuote + generalPrefix))
	generalRange := &protocol.MemoryArchiveRange{Start: generalStart, End: generalStart + int64(len(independentQuote))}

	// 1. Forged SourceRange (claiming sharedQuote inside General section's byte range) must be rejected.
	badRows, err := f.h.Store.enqueueUpload(ctx, f.a, uploadInput{
		agent: f.agent, request: NewID(), filename: "forged-range.zip",
		raw: uploadZIP(t, []uploadFixture{{"campaigns.md", v1Doc}}),
	})
	if err != nil || len(badRows) != 1 {
		t.Fatal(err, len(badRows))
	}
	badCmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, badRows[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, badRows[0].ID, protocol.MemoryExtractionReport{
		ClaimToken:      badCmd.ClaimToken,
		SourceSpans:     true,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{Detailed: true, Reviewed: []string{"campaigns.md"}},
		Candidates: []protocol.MemoryExtractionCandidate{{
			Title: "伪造区间", Summary: "伪造区间", Content: sharedQuote, Evidence: sharedQuote, SourcePath: "campaigns.md", SourceRange: generalRange, Reviewed: true,
		}},
	}, true); err != nil {
		t.Fatal(err)
	}
	badInfo, err := db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: badRows[0].ID})
	if err != nil || badInfo.Status != "failed" || badInfo.ErrorCode != "invalid_experience" {
		t.Fatalf("expected forged SourceRange to fail with invalid_experience, got %+v err=%v", badInfo, err)
	}

	// 2. Round 1 (same round): both Spring & Autumn share sharedQuote, plus 1 independent rule — all 3 must be saved with unambiguous section anchors.
	rowsV1, err := f.h.Store.enqueueUpload(ctx, f.a, uploadInput{
		agent: f.agent, request: NewID(), filename: "campaigns.zip",
		raw: uploadZIP(t, []uploadFixture{{"campaigns.md", v1Doc}}),
	})
	if err != nil || len(rowsV1) != 1 {
		t.Fatal(err, len(rowsV1))
	}
	cmdV1, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rowsV1[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rowsV1[0].ID, protocol.MemoryExtractionReport{
		ClaimToken:      cmdV1.ClaimToken,
		SourceSpans:     true,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{Detailed: true, Reviewed: []string{"campaigns.md"}},
		Candidates: []protocol.MemoryExtractionCandidate{
			{Title: "春季活动审批规则", Summary: "春季活动", Content: "春季活动：" + sharedQuote, Evidence: sharedQuote, SourcePath: "campaigns.md", SourceRange: springRange, Reviewed: true},
			{Title: "秋季活动审批规则", Summary: "秋季活动", Content: "秋季活动：" + sharedQuote, Evidence: sharedQuote, SourcePath: "campaigns.md", SourceRange: autumnRange, Reviewed: true},
			{Title: "通用发布规范", Summary: "通用发布规范", Content: independentQuote, Evidence: independentQuote, SourcePath: "campaigns.md", SourceRange: generalRange, Reviewed: true},
		},
	}, true); err != nil {
		t.Fatal(err)
	}
	infoV1, err := db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: rowsV1[0].ID})
	if err != nil || infoV1.Status != "completed" || len(infoV1.ResultIds) != 3 {
		t.Fatalf("expected all 3 cards saved in v1, got %+v err=%v", infoV1, err)
	}
	v1ByTitle := map[string]Memory{}
	for _, m := range f.memories(t) {
		v1ByTitle[m.Title] = m
	}
	if len(v1ByTitle) != 3 {
		t.Fatalf("expected 3 distinct cards in v1, got %d: %+v", len(v1ByTitle), v1ByTitle)
	}

	// 3. ZIP v2: edit ONLY Autumn section (5000 -> 8000) while Spring keeps sharedQuote (5000) — must update Autumn in-place without unresolved_update.
	v2Doc := springPrefix + sharedQuote + autumnPrefix + updatedAutumnQuote + generalPrefix + independentQuote + "\n"
	v2AutumnRange := &protocol.MemoryArchiveRange{Start: autumnStart, End: autumnStart + int64(len(updatedAutumnQuote))}
	rowsV2, err := f.h.Store.enqueueUpload(ctx, f.a, uploadInput{
		agent: f.agent, request: NewID(), filename: "campaigns.zip",
		raw: uploadZIP(t, []uploadFixture{{"campaigns.md", v2Doc}}),
	})
	if err != nil || len(rowsV2) != 1 {
		t.Fatal(err, len(rowsV2))
	}
	cmdV2, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rowsV2[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, rowsV2[0].ID, protocol.MemoryExtractionReport{
		ClaimToken:      cmdV2.ClaimToken,
		SourceSpans:     true,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{Detailed: true, Reviewed: []string{"campaigns.md"}},
		Candidates: []protocol.MemoryExtractionCandidate{
			{Title: "秋季活动审批规则", Summary: "秋季活动", Content: "秋季活动：" + updatedAutumnQuote, Evidence: updatedAutumnQuote, SourcePath: "campaigns.md", SourceRange: v2AutumnRange, Reviewed: true},
		},
	}, true); err != nil {
		t.Fatal(err)
	}
	infoV2, err := db.New(f.h.Store.Pool).SeeyonUploadInfo(ctx, db.SeeyonUploadInfoParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, ID: rowsV2[0].ID})
	if err != nil || infoV2.Status != "completed" || infoV2.ErrorCode != "" || len(infoV2.ResultIds) != 3 {
		t.Fatalf("expected v2 single-section update to complete with 3 cards, got %+v err=%v", infoV2, err)
	}
	v2ByTitle := map[string]Memory{}
	for _, m := range f.memories(t) {
		v2ByTitle[m.Title] = m
	}
	if v2ByTitle["春季活动审批规则"].ID != v1ByTitle["春季活动审批规则"].ID || v2ByTitle["春季活动审批规则"].Checksum != v1ByTitle["春季活动审批规则"].Checksum {
		t.Fatalf("Spring card should remain unchanged: before=%+v after=%+v", v1ByTitle["春季活动审批规则"], v2ByTitle["春季活动审批规则"])
	}
	if v2ByTitle["通用发布规范"].ID != v1ByTitle["通用发布规范"].ID || v2ByTitle["通用发布规范"].Checksum != v1ByTitle["通用发布规范"].Checksum {
		t.Fatalf("General card should remain unchanged: before=%+v after=%+v", v1ByTitle["通用发布规范"], v2ByTitle["通用发布规范"])
	}
	if v2ByTitle["秋季活动审批规则"].ID != v1ByTitle["秋季活动审批规则"].ID || v2ByTitle["秋季活动审批规则"].SourceEvidence != updatedAutumnQuote {
		t.Fatalf("Autumn card should update in-place to 8000 rule: before=%+v after=%+v", v1ByTitle["秋季活动审批规则"], v2ByTitle["秋季活动审批规则"])
	}
}
