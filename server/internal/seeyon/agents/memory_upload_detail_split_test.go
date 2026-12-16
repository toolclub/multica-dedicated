package agents

import (
	"context"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestDetailedSameBytesReviewKeepsOldCardAndSavesDisjointFindings(t *testing.T) {
	f := mergeFixture(t)
	const left = "Match the invoice serial before acknowledging delivery."
	const right = "Use a 37 gram control weight to check the scale."
	const both = left + " " + right
	const hidden = "Keep a restricted warehouse marker."
	const hiddenCheck = "Read the warehouse-specific counter."
	const removed = hidden + " " + hiddenCheck
	const other = "Check the receipt before preparing an invoice."
	legacy := rule(both)
	legacy.Title = "Receiving checklist"
	legacy.Content = "Receiving has two checks."
	body := both + "\n" + other + "\n" + removed
	if first := f.revision(t, body, legacy, rule(other), rule(removed)); first.Status != "completed" {
		t.Fatal(first.ErrorCode)
	}
	before := f.entries(t)
	deleted := before[removed]
	fileCall(t, f.service, f.a, "DELETE", "/memory/"+deleted.ID, map[string]string{"checksum": deleted.Checksum}, 200, nil)
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-detail-review-v1"]'::jsonb) WHERE id=$1`, f.rt)
	ctx := context.Background()
	in := uploadInput{agent: f.agent, request: NewID(), filename: "review.zip", raw: uploadZIP(t, []uploadFixture{{reviewPath, body}})}
	jobs, err := f.h.Store.enqueueUpload(ctx, f.a, in)
	if err != nil || len(jobs) != 1 || jobs[0].Status != "queued" {
		t.Fatalf("expected a detailed repair: %v %+v", err, jobs)
	}
	cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobs[0].ID, true)
	if err != nil || cmd.ArchiveDelta != nil {
		t.Fatal("expected a full claim", err)
	}
	cs := []protocol.MemoryExtractionCandidate{rule(left), rule(right), rule(other), rule(left), rule(hidden), rule(hiddenCheck)}
	cs[2].Content = "Paraphrase of the previous result for this same quotation"
	cs[3].Content = "A second model paraphrase of the same invoice rule"
	coverage := testReviewed(t, cmd)
	coverage.Detailed = true
	report := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, ArchiveCoverage: coverage, Candidates: cs}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, jobs[0].ID, report, true); err != nil {
		t.Fatal(err)
	}
	after := f.entries(t)
	if len(after) != 4 || after[left].Content != left || after[right].Content != right || after[legacy.Content].Checksum != before[legacy.Content].Checksum || after[other].Checksum != before[other].Checksum {
		var code string
		_ = f.h.Store.Pool.QueryRow(ctx, `SELECT error_code FROM seeyon_memory_upload WHERE id=$1`, jobs[0].ID).Scan(&code)
		t.Fatalf("non-destructive split failed: retained %d rows, job code %q", len(after), code)
	}
	newRight := strings.Replace(right, "37", "42", 1)
	updated := f.revision(t, strings.Replace(body, right, newRight, 1), rule(newRight))
	if updated.Status != "completed" {
		t.Fatalf("source revision failed: %s", updated.ErrorCode)
	}
	last := f.entries(t)
	if last[newRight].ID != after[right].ID || last[left].Checksum != after[left].Checksum || last[legacy.Content].Status != "pending" || last[legacy.Content].ID != before[legacy.Content].ID || last[other].Checksum != after[other].Checksum {
		t.Fatal("revision must retain A and unrelated cards, update B in place, and keep the outdated overview outside runtime delivery")
	}
	var events int
	if err = f.h.Store.Pool.QueryRow(ctx, `SELECT count(*) FROM seeyon_agent_memory_event WHERE memory_id=$1 AND action='updated' AND entry_status='pending'`, last[legacy.Content].ID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("missing status-change audit, events=%d, err=%v", events, err)
	}

}

func TestDetailedRepairProtectsEditedDisabledDeletedAndLegacySources(t *testing.T) {
	const first = "Inspect the first shipping label."
	const second = "Inspect the second loading seal."
	source := first + " " + second
	cs := []protocol.MemoryExtractionCandidate{rule(first), rule(second)}
	whole := uploadarchive.Location{Unit: source, Heading: "test", Start: 0, End: int64(len(source))}
	locations := map[string]map[string]uploadarchive.Location{reviewPath: {
		first:  {Unit: source, Heading: whole.Heading, Start: 0, End: int64(len(first))},
		second: {Unit: source, Heading: whole.Heading, Start: int64(len(first) + 1), End: whole.End},
	}}
	broad := uploadOrigin{m: Memory{ID: NewID(), SourcePath: reviewPath}, current: whole, sourcePresent: true, anchor: newUploadAnchor("sample", source, whole)}
	for _, change := range []func(*uploadOrigin){
		func(o *uploadOrigin) { o.m.ManuallyEdited = true },
		func(o *uploadOrigin) { o.m.Status = "disabled" },
		func(o *uploadOrigin) { o.deleted = true; o.sourcePresent = false },
		func(o *uploadOrigin) { o.deleted = true; o.sourcePresent = false; o.anchor = uploadAnchor{} },
	} {
		o := broad
		change(&o)
		if add := detailReviewAdditions([]uploadOrigin{o}, locations, cs, make(map[string]bool)); len(add) != 0 {
			t.Fatal("a protected personal entry was reintroduced as split findings")
		}
	}
	existing := uploadOrigin{m: Memory{ID: NewID(), SourcePath: reviewPath}, current: locations[reviewPath][first], sourcePresent: true}
	if add := detailReviewAdditions([]uploadOrigin{broad, existing}, locations, cs, make(map[string]bool)); len(add) != 1 || !add[detailCitation{reviewPath, second}] {
		t.Fatal("an already retained fine-grained finding suppressed its independent sibling")
	}
	if add := detailReviewAdditions([]uploadOrigin{broad}, locations, cs[:1], make(map[string]bool)); len(add) != 0 {
		t.Fatal("one alternate phrasing is not evidence of multiple distinct findings")
	}
}

func TestRetireSplitOverviewOnlyAfterExactSourceReconstruction(t *testing.T) {
	const before = "In this cycle the limit is 30 grams."
	const after = "In this cycle the limit is 40 grams."
	const prefix = "Archive the invoice. "
	o := uploadOrigin{m: Memory{SourcePath: "ops.md", SourceEvidence: prefix + before}, anchor: uploadAnchor{SplitParent: true, Section: "north", Unit: Digest([]byte(prefix + before))}}
	c := splitQuoteRevision{path: "ops.md", section: "north", priorUnit: o.anchor.Unit, before: before, after: after, currentUnit: prefix + after}
	if revisedSplitSource(o, []splitQuoteRevision{c}) != prefix+after {
		t.Fatal("source replacement not established")
	}
	for _, change := range []func(*splitQuoteRevision){
		func(c *splitQuoteRevision) { c.section = "south" },
		func(c *splitQuoteRevision) { c.path = "another.md" },
		func(c *splitQuoteRevision) { c.currentUnit = "Additional unreviewed condition. " + c.currentUnit },
		func(c *splitQuoteRevision) { c.currentUnit += " " + c.after },
	} {
		variant := c
		change(&variant)
		if revisedSplitSource(o, []splitQuoteRevision{variant}) != "" {
			t.Fatal("an unverifiable or foreign replacement retired an old card")
		}
	}
}
