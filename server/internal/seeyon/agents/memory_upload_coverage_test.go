package agents

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func testReviewed(t *testing.T, cmd *protocol.MemoryExtractionCommand) *protocol.MemoryArchiveCoverage {
	t.Helper()
	if cmd.ArchiveDelta != nil {
		return &protocol.MemoryArchiveCoverage{Reviewed: cmd.ArchiveDelta.Paths}
	}
	a, err := uploadarchive.Open(cmd.Archive)
	if err != nil {
		t.Fatal(err)
	}
	return &protocol.MemoryArchiveCoverage{Reviewed: a.Paths()}
}

func TestArchiveCoverageRejectsEarlyOrUnjustifiedCompletion(t *testing.T) {
	raw := uploadZIP(t, []uploadFixture{{"activity/a.md", firstFinding}, {"activity/backup/a.md", firstFinding}, {"activity/rules.md", secondFinding}, {"image.bin", "\x00"}})
	a, err := uploadarchive.Open(raw)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	good := protocol.MemoryArchiveCoverage{Reviewed: []string{"activity/a.md", "activity/rules.md"}, Skipped: []string{"image.bin", "activity/backup/a.md"}}
	c := uploadCandidate(firstFinding)
	c.SourcePath = "activity/a.md"
	counts, ok, e := validateArchiveCoverage(ctx, a, nil, &good, []protocol.MemoryExtractionCandidate{c, c})
	if e != nil || !ok || counts != (coverageCounts{Total: 4, Reviewed: 2, Skipped: 2, WithResults: 1}) {
		t.Fatal(counts, ok, e)
	}
	for _, bad := range []*protocol.MemoryArchiveCoverage{nil, {Reviewed: good.Reviewed}, {Reviewed: []string{"activity/a.md", "activity/a.md"}, Skipped: good.Skipped}, {Reviewed: []string{"activity/a.md"}, Skipped: []string{"activity/rules.md", "activity/backup/a.md", "image.bin"}}} {
		if _, ok, e := validateArchiveCoverage(ctx, a, nil, bad, nil); e != nil || ok {
			t.Fatal("accepted incomplete collection", bad, e)
		}
	}
	c.SourcePath = "image.bin"
	if _, ok, e := validateArchiveCoverage(ctx, a, nil, &good, []protocol.MemoryExtractionCandidate{c}); e != nil || ok {
		t.Fatal("source points outside reviewed set", e)
	}
	delta := &protocol.MemoryArchiveDelta{Paths: []string{"activity/rules.md"}}
	if _, ok, e := validateArchiveCoverage(ctx, a, delta, &good, nil); e != nil || ok {
		t.Fatal("accepted extraneous members in delta coverage", e)
	}
}

func TestArchiveCoverageLeaseIncludesModelAndReportTime(t *testing.T) {
	f, _ := newMemoryUploadDBFixture(t)
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	ctx := context.Background()
	raw := uploadZIP(t, []uploadFixture{{"nested/long.md", strings.Repeat("x", 41*uploadarchive.ReviewWindowBytes)}})
	in := uploadInput{agent: f.agent, request: NewID(), filename: "coverage.zip", raw: raw}
	jobs, err := f.h.Store.enqueueUpload(ctx, f.a, in)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobs[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.ArchiveReviewSeconds != 1350 {
		t.Fatalf("review budget %d", cmd.ArchiveReviewSeconds)
	}
	var leaseSeconds int
	if err = f.h.Store.Pool.QueryRow(ctx, `SELECT floor(extract(epoch FROM available_at-updated_at))::int FROM seeyon_memory_upload WHERE id=$1`, jobs[0].ID).Scan(&leaseSeconds); err != nil || leaseSeconds < 1470 || leaseSeconds > 1475 {
		t.Fatalf("lease %d, error %v", leaseSeconds, err)
	}
}

func TestArchiveResultLimitTerminatesWithoutAutomaticReplay(t *testing.T) {
	f, _ := newMemoryUploadDBFixture(t)
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	ctx := context.Background()
	raw := uploadZIP(t, []uploadFixture{{"review.md", firstFinding}})
	jobs, err := f.h.Store.enqueueUpload(ctx, f.a, uploadInput{agent: f.agent, request: NewID(), filename: "review.zip", raw: raw})
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobs[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	report := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, ErrorCode: "memory_limit_exceeded"}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobs[0].ID, report, true); err != nil {
		t.Fatal(err)
	}
	var status, code string
	var attempts int
	if err = f.h.Store.Pool.QueryRow(ctx, `SELECT status,error_code,attempts FROM seeyon_memory_upload WHERE id=$1`, jobs[0].ID).Scan(&status, &code, &attempts); err != nil || status != "failed" || code != "memory_limit_exceeded" || attempts != 1 || len(f.memories(t)) != 0 {
		t.Fatalf("status=%s error=%s attempts=%d: %v", status, code, attempts, err)
	}
}

func TestArchiveCheckpointRetainsCardsAndClaimsOnlyUnfinishedSpan(t *testing.T) {
	f := mergeFixture(t)
	ctx := context.Background()
	const path = "docs/review.md"
	const other = "docs/another.md"
	const first = "The list is sorted by sequence. Find the new position by its exact code."
	const missing = "Use the current environment's application management page to obtain the code."
	const unaffected = "The stable test catalog maps storage roles to approved groups."
	text := first + "\n\n" + missing + "\n"
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-detail-review-v1"]'::jsonb) WHERE id=$1`, f.rt)
	store := f.h.Store
	jobs, err := store.enqueueUpload(ctx, f.a, uploadInput{agent: f.agent, request: NewID(), filename: "review.zip", raw: uploadZIP(t, []uploadFixture{{path, text}, {other, unaffected}})})
	if err != nil || len(jobs) != 1 {
		t.Fatalf("enqueue: %v %#v", err, jobs)
	}
	id := jobs[0].ID
	claim := func() *protocol.MemoryExtractionCommand {
		t.Helper()
		cmd, err := store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id, true)
		if err != nil || !cmd.SourceSpans {
			t.Fatalf("claim: %v %#v", err, cmd)
		}
		return cmd
	}
	card := func(path, body string) protocol.MemoryExtractionCandidate {
		return protocol.MemoryExtractionCandidate{Title: body, Summary: body, Content: body, Evidence: body, SourcePath: path, Reviewed: true}
	}
	span := protocol.MemoryArchiveRange{Start: int64(len(first) + 2), End: int64(len(text) - 1)}
	cmd := claim()
	partial := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, SourceSpans: true,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{Reviewed: []string{other}, Pending: map[string][]protocol.MemoryArchiveRange{path: {span}}},
		Candidates:      []protocol.MemoryExtractionCandidate{card(path, first), card(other, unaffected)}}
	report := func(r protocol.MemoryExtractionReport) {
		t.Helper()
		if err := store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id, r, true); err != nil {
			t.Fatal(err)
		}
	}
	report(partial)
	report(partial) // lost acknowledgement
	entryIDs := make(map[string]string)
	for _, m := range f.memories(t) {
		entryIDs[m.ID] = m.Checksum
	}
	if len(entryIDs) != 2 {
		t.Fatalf("verified entries did not persist: %d", len(entryIDs))
	}
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET available_at=now()-interval '1 second' WHERE id=$1`, id)
	cmd = claim()
	if cmd.ArchiveDelta == nil || len(cmd.ArchiveDelta.Paths) != 1 || cmd.ArchiveDelta.Paths[0] != path ||
		!slices.Equal(cmd.ArchiveDelta.Ranges[path], []protocol.MemoryArchiveRange{span}) {
		t.Fatalf("claim replayed unrelated sources: %#v", cmd.ArchiveDelta)
	}
	report(protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, SourceSpans: true,
		ArchiveCoverage: &protocol.MemoryArchiveCoverage{Reviewed: []string{path}, Detailed: true},
		Candidates:      []protocol.MemoryExtractionCandidate{card(path, missing)}})
	newEntries := f.memories(t)
	if len(newEntries) != 3 {
		t.Fatalf("expected 3 entries after focused review: %d", len(newEntries))
	}
	for _, entry := range newEntries {
		if checksum, ok := entryIDs[entry.ID]; ok && checksum != entry.Checksum {
			t.Fatalf("focused review modified an existing card: %s", entry.ID)
		}
	}
}
