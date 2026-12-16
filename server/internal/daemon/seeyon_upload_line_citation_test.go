package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestArchiveGroundsProviderLineCitationsBeforeIndependentReview(t *testing.T) {
	const path = "reports/nested/retrospective.md"
	const one = "Count the sealed boxes before recording the overnight transfer."
	const two = "Keep the signed delivery slip until the destination accepts the parcel."
	src := "## Intake\n" + one + "\n## Release\n" + two
	srv := archiveTestGateway(t, "codex", func(w archiveWindow) any {
		return recordWindow(
			protocol.MemoryExtractionCandidate{Title: "Count boxes", Summary: "Overnight transfer", Content: one, Evidence: "source_path: " + path + ", lines 2-2"},
			protocol.MemoryExtractionCandidate{Title: "Preserve slip", Summary: "Destination acceptance", Content: two, Evidence: "source_path: " + path + ", lines 4-4"},
		)
	}, func(docs []archiveCitation) []int {
		if len(docs) != 2 {
			t.Errorf("received %d proposals", len(docs))
		}
		var kept []int
		for _, d := range docs {
			if d.Candidate.SourcePath != path || !strings.Contains(src, d.Candidate.Evidence) || strings.HasPrefix(d.Candidate.Evidence, "source_path:") {
				t.Error("reviewer did not receive original source evidence")
			}
			if d.Candidate.Evidence == one && d.Heading == "Intake" {
				kept = append(kept, d.Index)
			}
		}
		return kept
	})
	defer srv.Close()
	m := extractionModel{provider: "codex", endpoint: srv.URL, model: "fixed", headers: http.Header{}}
	got, cov, err := m.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{path: src})})
	if err != nil || cov == nil || !cov.Detailed || len(got) != 1 || got[0].Evidence != one || !got[0].Reviewed {
		t.Fatalf("coverage=%v accepted=%d err=%v", cov != nil, len(got), err)
	}
}

func TestDetailedDocumentUsesResolvedEvidenceWithoutArchivePath(t *testing.T) {
	const text = "Confirm both crates before scheduling the pickup."
	srv := archiveTestGateway(t, "codex", func(w archiveWindow) any {
		return recordWindow(protocol.MemoryExtractionCandidate{Title: "Pickup", Summary: "Scheduling", Content: text, Evidence: "source_path: report.md, lines 2-2"})
	}, acceptAll)
	defer srv.Close()
	model := extractionModel{provider: "codex", endpoint: srv.URL, model: "fixed", headers: http.Header{}}
	got, err := model.extractUpload(context.Background(), protocol.MemoryExtractionCommand{DocumentName: "report.md", Source: "## Scheduling\n" + text})
	if err != nil || len(got) != 1 || got[0].Evidence != text || got[0].SourcePath != "" || !got[0].Reviewed {
		t.Fatalf("standalone document contract: accepted=%d err=%v", len(got), err)
	}
}

func TestResolvedReferenceCannotIncludePrivateAdjacentDetail(t *testing.T) {
	const line = "Verify the invoice before handover; contact security@example.test."
	sections, _ := archiveSections(line, archiveOutline{})
	srv := archiveTestGateway(t, "codex", func(w archiveWindow) any {
		return recordWindow(protocol.MemoryExtractionCandidate{Title: "Handover", Summary: "Invoicing", Content: "Verify the invoice.", Evidence: "source_path: report.md, lines 1-1"})
	}, acceptAll)
	defer srv.Close()
	model := extractionModel{provider: "codex", endpoint: srv.URL, model: "fixed", headers: http.Header{}}
	got, err := model.reviewWindow(context.Background(), "fixed", archiveInstruction, archiveWindow{Path: "report.md", Text: line, Sections: sections, lastLineWhole: true})
	if err != nil || len(got) != 0 {
		t.Fatalf("private row was retained or blocked other findings: %d %v", len(got), err)
	}
}

func TestArchiveLineCitationCannotChangeSourceSectionOrWindow(t *testing.T) {
	const name = "a/review.txt"
	doc := "## First\nReceipt checked at intake.\r\nWeights reconciled before dispatch.\n\n## Second\nStore the receipt at destination."
	secs, _ := archiveSections(doc, archiveOutline{})
	w := archiveWindow{Path: name, Text: doc, Sections: secs, firstLineWhole: true, lastLineWhole: true}
	ref := func(path, coords string) string { return "source_path: " + path + ", lines " + coords }
	if got := w.lineCitation(ref(name, "2-3")); got != "Receipt checked at intake.\r\nWeights reconciled before dispatch." {
		t.Fatalf("did not preserve literal CRLF evidence: %q", got)
	}
	if w.lineCitation("原文：Weights reconciled before dispatch.") != "Weights reconciled before dispatch." {
		t.Fatal("verbatim labelled line lost")
	}
	for _, bad := range []string{"原文：Weights reconciled", "原文：Weights normalized before dispatch.", ref("review.txt", "2-2"), ref("../"+name, "2-2"), ref(name, "2-6"), ref(name, "4-4"), ref(name, "1-1"), ref(name, "0-2"), ref(name, "3-2"), ref(name, "2-900"), ref(name, "2-2 appendix"), "some other evidence"} {
		if w.lineCitation(bad) != "" {
			t.Fatalf("unsafe locator accepted: %s", bad)
		}
	}
	w.Text = "partial previous line\nA complete authorized sentence.\nleft portion of another line"
	w.Sections, _ = archiveSections(w.Text, archiveOutline{})
	w.Offset = 150
	w.firstLineWhole = false
	w.lastLineWhole = false
	if w.lineCitation(ref(name, "1-1")) != "" || w.lineCitation(ref(name, "3-3")) != "" || w.lineCitation(ref(name, "2-2")) == "" {
		t.Fatal("incomplete physical line was eligible")
	}
	pos := int64(strings.Index(w.Text, "complete authorized")) + w.Offset
	w.Changes = []uploadarchive.ByteRange{{Start: pos, End: pos + 1}}
	if w.lineCitation(ref(name, "2-2")) == "" {
		t.Fatal("changed line eliminated")
	}
	w.Changes = []uploadarchive.ByteRange{{Start: w.Offset, End: w.Offset + 3}}
	if w.lineCitation(ref(name, "2-2")) != "" {
		t.Fatal("unchanged context became a delta finding")
	}
	w = archiveWindow{Path: name, Text: "Read the red checklist.\n\nRead the blue checklist.\n", lastLineWhole: true, Sections: []archiveSection{{ID: 1, FirstLine: 1, LastLine: 3}}}
	if w.lineCitation(ref(name, "1-3")) != "" {
		t.Fatal("an elided table row was crossed")
	}
	w.Text = "Same repeated sentence.\nSame repeated sentence.\n"
	if w.lineCitation(ref(name, "1-1")) != "" {
		t.Fatal("ambiguous evidence was accepted")
	}
}

func TestUngroundedArchiveDoesNotCountAsReviewedButPrivacyExclusionsDo(t *testing.T) {
	const path = "review.md"
	const one = "Verify the printed receipt against the handover total."
	const two = "The recipient checks the transfer after delivery."
	const source = "## Handover\n" + one + "\n## Receipt\n" + two
	for _, mode := range []string{"permanent bad reference", "privacy only", "explicitly none", "scoped recovery"} {
		t.Run(mode, func(t *testing.T) {
			var calls int
			srv := archiveTestGateway(t, "codex", func(w archiveWindow) any {
				calls++
				c := protocol.MemoryExtractionCandidate{Title: "Receipt verification", Summary: "Before recording a handover", Content: one, Evidence: "source_path: ../../wrong.md, lines 1-1"}
				switch mode {
				case "privacy only":
					c.Content = "contact: synthetic.person@example.com"
				case "explicitly none":
					return map[string]any{"disposition": "no_reusable_knowledge", "candidates": []any{}, "skipped_sections": []int{1, 2}}
				case "scoped recovery":
					if len(w.Sections) == 1 {
						c.Evidence = "原文：" + strings.TrimSpace(w.Text)
						c.Content = strings.TrimSpace(w.Text)
					}
				}
				return recordWindow(c)
			}, acceptAll)
			defer srv.Close()
			m := extractionModel{provider: "codex", endpoint: srv.URL, model: "fixed", headers: http.Header{}}
			got, coverage, err := m.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{path: source})})
			if mode == "permanent bad reference" {
				if err == nil || coverage != nil || len(got) != 0 {
					t.Fatal("unbound claims counted as reviewed")
				}
				return
			}
			if err != nil || coverage == nil || !coverage.Detailed {
				t.Fatal("explicit or local privacy exclusion prevented review", err)
			}
			if mode == "scoped recovery" {
				if len(got) != 2 || calls > 4 {
					t.Fatal("sections not recovered with bounded calls", len(got), calls)
				}
			} else if len(got) != 0 {
				t.Fatal("exclusion produced private memory")
			}
		})
	}
}
