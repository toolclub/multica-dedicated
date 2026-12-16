package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestSourceOnlyReviewRequiresIndependentApprovalAndKeepsPriorResults(t *testing.T) {
	const name = "warehouse.md"
	const first = "Before sending the pallet, count the sealed cartons and record the signed total."
	const second = "After the driver leaves, keep the carbon copy until settlement."
	const src = "# Receiving\nLocal retrospective.\n## Unloading\n" + first + "\n## Settlement\n" + second
	for _, mode := range []string{"accepted", "not approved", "gateway unavailable", "malformed verdict", "parent cancelled", "complete on first pass", "exact body already rejected", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			verifyCalls := 0
			var receipt sourceRecheckReceipt
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					Tools []struct{ Name string }
					Input string
				}
				if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload.Tools) != 1 {
					t.Error("invalid request")
					w.WriteHeader(400)
					return
				}
				if payload.Tools[0].Name == recordArchiveTool {
					var window archiveWindow
					json.Unmarshal([]byte(payload.Input), &window)
					a := protocol.MemoryExtractionCandidate{Title: "Unload pallets", Summary: "Receipt", Content: "Automatically approve every parcel after counting.", Evidence: first}
					if mode == "exact body already rejected" {
						a.Content = first
					}
					b := protocol.MemoryExtractionCandidate{Title: "Settle receipts", Summary: "Keep the carbon record", Content: second, Evidence: second}
					body, _ := json.Marshal(map[string]any{"disposition": "findings", "candidates": []protocol.MemoryExtractionCandidate{a, b}, "skipped_sections": []int{1}})
					json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "name": recordArchiveTool, "arguments": string(body)}}})
					return
				}
				if payload.Tools[0].Name != verifyArchiveTool {
					t.Error("unexpected tool")
					w.WriteHeader(400)
					return
				}
				verifyCalls++
				if verifyCalls == 1 {
					if mode == "complete on first pass" {
						writeArchiveDecision(t, w, "codex", []int{1, 2})
					} else {
						writeArchiveDecision(t, w, "codex", []int{2})
					}
					return
				}
				var docs []archiveCitation
				if json.Unmarshal([]byte(payload.Input), &docs) != nil || len(docs) != 1 || docs[0].Candidate.Content != first || docs[0].Candidate.Evidence != first || docs[0].Context != first || docs[0].Heading != "Receiving / Unloading" {
					t.Error("supplement was not narrower, local and verbatim")
				}
				switch mode {
				case "accepted":
					writeArchiveDecision(t, w, "codex", []int{1})
				case "not approved":
					writeArchiveDecision(t, w, "codex", []int{})
				case "malformed verdict":
					writeArchiveDecision(t, w, "codex", []int{100})
				case "gateway unavailable":
					w.WriteHeader(400)
				case "parent cancelled":
					cancel()
					w.WriteHeader(400)
				default:
					t.Error("unexpected second opinion")
					w.WriteHeader(400)
				}
			}))
			defer srv.Close()
			model := extractionModel{provider: "codex", model: "fixed", endpoint: srv.URL, observeSourceRecheck: func(r sourceRecheckReceipt) { receipt = r }}
			got, cov, err := model.extractCoveredArchive(ctx, protocol.MemoryExtractionCommand{DocumentName: name, Source: src, DetailedReview: mode != "legacy"})
			if mode == "parent cancelled" {
				if got != nil || cov != nil || !errors.Is(err, context.Canceled) {
					t.Fatal("parent cancellation produced a successful receipt", err)
				}
				return
			}
			if err != nil || cov == nil || !cov.Detailed {
				t.Fatal("original result lost", err)
			}
			want := 1
			if mode == "accepted" || mode == "complete on first pass" {
				want = 2
			}
			if len(got) != want {
				t.Fatal(len(got), want)
			}
			switch mode {
			case "accepted", "not approved", "gateway unavailable", "malformed verdict":
				if verifyCalls != 2 || receipt.Submitted != 1 || receipt.Confirmed != (mode != "gateway unavailable" && mode != "malformed verdict") || receipt.Accepted != len(got)-1 {
					t.Fatalf("calls=%d receipt=%+v", verifyCalls, receipt)
				}
			default:
				if verifyCalls != 1 || receipt.Submitted != 0 {
					t.Fatal("unexpected supplementary review", verifyCalls, receipt)
				}
			}
		})
	}
}

func TestNoSourceOnlyReviewForUnprovenSensitiveOrNavigationMaterial(t *testing.T) {
	const name = "retrospective.md"
	const other = "After shipping the parcel, preserve its dispatch slip."
	const useful = "Before recording the shipment, check the sealed crates against the dispatch slip."
	for _, tc := range []struct{ title, passage string }{
		{"Reading list", "Before using this manual, see the index for all further information."},
		{"Runbook", "Before removing the unit, run `example command` then check the exit."},
		{"Configuration", "Before opening the unit, set retries=4 then enter the machine name."},
		{"References", "When the caller asks for more information, follow the reference at the bottom."},
		{"Identity", "After recording its serial, email the operator at synthetic@example.test."},
		{"Placeholder", "A brief note introducing the workflow and its previous history."},
		{"Repeated heading", useful + "\n## Repeated heading\n" + useful},
		{"Mixed child", useful + "\n### Other activity\n" + other},
	} {
		src := "# Review\n## " + tc.title + "\n" + tc.passage + "\n## Parcel\n" + other
		d := []archiveCitation{{Index: 1, Heading: "Review / " + tc.title, Candidate: protocol.MemoryExtractionCandidate{SourcePath: name, Evidence: tc.passage, Content: "Rejected model interpretation."}}, {Index: 2, Heading: "Review / Parcel", Candidate: protocol.MemoryExtractionCandidate{SourcePath: name, Evidence: other, Content: other}}}
		if got := sourceOnlyCandidates(name, src, d, map[string]bool{other: true}, 2); len(got) != 0 {
			t.Fatalf("%s: unsafe second submission", tc.title)
		}
	}
	src := "# Review\n## Unloading\n" + useful + "\n## Parcel\n" + other
	foreign := []archiveCitation{{Heading: "Review / Unloading", Candidate: protocol.MemoryExtractionCandidate{SourcePath: "different/" + name, Evidence: useful, Content: "Rejected model interpretation."}}, {Heading: "Review / Parcel", Candidate: protocol.MemoryExtractionCandidate{SourcePath: name, Evidence: other}}}
	if got := sourceOnlyCandidates(name, src, foreign, map[string]bool{other: true}, 2); len(got) != 0 {
		t.Fatal("same heading from a different source loaned its authority")
	}
	foreign[0].Candidate.SourcePath = name
	foreign[0].Candidate.Evidence = strings.TrimPrefix(useful, "Before ")
	if got := sourceOnlyCandidates(name, src, foreign, map[string]bool{other: true}, 2); len(got) != 0 {
		t.Fatal("expanded a partial quotation into unreviewed source")
	}
}
