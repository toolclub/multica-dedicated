package daemon

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func reviewArchiveZIP(t *testing.T, docs map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range docs {
		file, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func archiveTestGateway(t *testing.T, provider string, extract func(archiveWindow) any, verify func([]archiveCitation) []int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools    []struct{ Name string }
			Messages []struct{ Content string }
			Input    string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Tools) != 1 {
			t.Error("expected one scoped model tool")
			http.Error(w, "invalid request", 400)
			return
		}
		input := req.Input
		if provider == "claude" {
			input = req.Messages[0].Content
		}
		switch req.Tools[0].Name {
		case verifyArchiveTool:
			var docs []archiveCitation
			if err := json.Unmarshal([]byte(input), &docs); err != nil {
				t.Error(err)
				return
			}
			writeArchiveDecision(t, w, provider, verify(docs))
		case recordArchiveTool:
			var window archiveWindow
			if err := json.Unmarshal([]byte(input), &window); err != nil {
				t.Error(err)
				return
			}
			args := extract(window)
			if provider == "claude" {
				json.NewEncoder(w).Encode(map[string]any{"stop_reason": "tool_use", "content": []any{map[string]any{"type": "tool_use", "name": recordArchiveTool, "input": args}}})
			} else {
				encoded, _ := json.Marshal(args)
				json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "name": recordArchiveTool, "arguments": string(encoded)}}})
			}
		default:
			t.Errorf("unexpected tool %s", req.Tools[0].Name)
		}
	}))
}
func recordWindow(c ...protocol.MemoryExtractionCandidate) map[string]any {
	if len(c) == 0 {
		return map[string]any{"disposition": "no_reusable_knowledge", "candidates": []any{}, "finished": true}
	}
	return map[string]any{"disposition": "findings", "candidates": c, "finished": true}
}
func acceptAll(docs []archiveCitation) []int {
	ids := make([]int, len(docs))
	for i := range ids {
		ids[i] = i + 1
	}
	return ids
}
func TestArchiveModelToolsScopedReadsAndVerifiedNestedProvenance(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			const q = "When the scale drifts 27 grams, repeat the sealed-weight comparison."
			const q2 = "Two independent callbacks credited one account. Keep one receipt per merchant and payment."
			const long = "night-shift/receiving/review.md"
			const other = "day/merchant.md"
			docs := map[string]string{long: strings.Repeat("x", 19<<10) + "\n" + q, other: q2}
			for i := 0; i < 21; i++ {
				docs[fmt.Sprintf("operations/report-%02d.md", i)] = "Attended the daily handover."
			}
			seen := map[string]string{}
			var mu sync.Mutex
			srv := archiveTestGateway(t, provider, func(w archiveWindow) any {
				mu.Lock()
				defer mu.Unlock()
				if w.Offset != int64(len(seen[w.Path])) {
					t.Errorf("skipped bytes in %s at %d", w.Path, w.Offset)
				}
				seen[w.Path] += w.Text
				for _, q := range []string{q, q2} {
					if strings.Contains(w.Text, q) {
						return recordWindow(protocol.MemoryExtractionCandidate{Title: "Observed finding", Summary: "When handling this specific issue", Content: q, Evidence: q})
					}
				}
				return recordWindow()
			}, acceptAll)
			defer srv.Close()
			p := extractionModel{provider: provider, model: "fixed", endpoint: srv.URL, headers: http.Header{}}
			got, coverage, e := p.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, docs)})
			if e != nil || len(got) != 2 || !got[0].Reviewed || !got[1].Reviewed || len(coverage.Reviewed) != len(docs) || len(coverage.Skipped) != 0 {
				t.Fatalf("result=%v coverage=%v err=%v", got, coverage, e)
			}
			for path, content := range docs {
				if seen[path] != content {
					t.Errorf("source not reviewed to EOF: %s", path)
				}
			}
			if files, e := os.ReadDir(tmp); e != nil || len(files) != 0 {
				t.Fatal("staging survived completion")
			}
		})
	}
}

func TestArchiveModelCannotReadOutsideSourceOrIgnoreCancellation(t *testing.T) {
	for _, s := range []string{"outside", "cancel"} {
		t.Run(s, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			target := filepath.Join(t.TempDir(), "private.txt")
			if err := os.WriteFile(target, []byte("private control"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			seen := make(chan bool, 1)
			g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if s == "cancel" {
					seen <- true
					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
					}
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"stop_reason": "tool_use", "content": []any{map[string]any{"type": "tool_use", "name": "read_sources", "input": map[string]any{"sources": []map[string]string{{"path": target}}}}}})
			}))
			defer g.Close()
			p := extractionModel{provider: "claude", endpoint: g.URL, model: "m", headers: http.Header{}}
			errc := make(chan error, 1)
			raw := reviewArchiveZIP(t, map[string]string{"doc.txt": "Private archive only."})
			go func() { _, e := p.extractUpload(ctx, protocol.MemoryExtractionCommand{Archive: raw}); errc <- e }()
			if s == "cancel" {
				select {
				case <-seen:
				case <-time.After(2 * time.Second):
					t.Fatal("did not start")
				}
				cancel()
			}
			select {
			case e := <-errc:
				if e == nil {
					t.Fatal("unexpected success")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("foreground preemption did not stop work")
			}
			if files, _ := os.ReadDir(tmp); len(files) != 0 {
				t.Fatal("private staging survived rejection")
			}
		})
	}
}

func TestArchiveMixedSourcesKeepIndependentResults(t *testing.T) {
	const quote = "When the weight differs by 27 grams, retest. Reweigh twice before recording acceptance."
	const source = "warehouse/review.txt"
	const backup = "backup/review.md"
	const secret = "Bearer fixtureCredentialMustNeverEnterTheModelResponse"
	zip := reviewArchiveZIP(t, map[string]string{source: quote, backup: quote, "appendix.png": "\x89PNG\r\n\x1a\n", "access.txt": "Some prose\n" + secret})
	srv := archiveTestGateway(t, "claude", func(w archiveWindow) any {
		if w.Path != source || strings.Contains(w.Text, secret) {
			t.Error("unexpected source submitted")
		}
		c := protocol.MemoryExtractionCandidate{Title: "Scale threshold", Summary: "Receiving scale differences", Content: "Check a 27 gram difference.", Evidence: quote}
		c2 := c
		c2.Title = "Retest before recording"
		c2.Content = "Weigh twice before writing the result."
		unsafe := c
		unsafe.Content = "At /Users/example/private."
		invented := c
		invented.Evidence = "This quotation does not appear in the source."
		return recordWindow(c, c, c2, unsafe, invented)
	}, func(docs []archiveCitation) []int {
		if len(docs) != 2 {
			t.Errorf("expected two validated proposals, got %d", len(docs))
		}
		return acceptAll(docs)
	})
	defer srv.Close()
	p := extractionModel{provider: "claude", endpoint: srv.URL, headers: http.Header{}, model: "test"}
	got, cov, err := p.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: zip})
	if err != nil || len(got) != 2 || got[0].SourcePath != source || got[1].Evidence != quote || !slices.Equal(cov.Reviewed, []string{source}) || !slices.Equal(cov.Skipped, []string{"access.txt", "appendix.png", backup}) {
		t.Fatalf("result=%v coverage=%v error=%v", got, cov, err)
	}
}

func TestExtractionRetriesOnlyTransientGatewayTurn(t *testing.T) {
	for _, tc := range []struct{ status, calls int }{{http.StatusBadGateway, 2}, {http.StatusUnauthorized, 1}} {
		n := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n++
			if n == 1 {
				w.WriteHeader(tc.status)
				return
			}
			fmt.Fprint(w, `{"ok":true}`)
		}))
		p := extractionModel{endpoint: server.URL, headers: http.Header{}}
		b, err := p.postExtraction(context.Background(), map[string]any{"input": "review"})
		server.Close()
		if n != tc.calls || (tc.calls == 1 && err == nil) || (tc.calls == 2 && (err != nil || string(b) != `{"ok":true}`)) {
			t.Fatalf("gateway status %d: calls=%d err=%v", tc.status, n, err)
		}
	}
}

func writeArchiveDecision(t *testing.T, w http.ResponseWriter, provider string, indices any) {
	t.Helper()
	args := map[string]any{"accepted_indices": indices}
	if provider == "claude" {
		json.NewEncoder(w).Encode(map[string]any{"stop_reason": "tool_use", "content": []any{map[string]string{"type": "text", "text": "irrelevant prose"}, map[string]any{"type": "tool_use", "name": verifyArchiveTool, "input": args}}})
		return
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Error(err)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "name": verifyArchiveTool, "arguments": string(raw)}}})
}

func TestArchiveVerificationRequiresIndexedToolDecisions(t *testing.T) {
	docs := []archiveCitation{{Index: 1, Candidate: protocol.MemoryExtractionCandidate{Title: "First"}, Context: "one"}, {Index: 2, Candidate: protocol.MemoryExtractionCandidate{Title: "Second"}, Context: "two"}}
	for _, tc := range []struct {
		name      string
		decisions []any
		wantIndex int
		fail      string
	}{
		{"mixed numbers", []any{[]any{2, 2, "1", 7, 0, nil}}, 2, ""},
		{"explicit rejection", []any{[]int{}}, 0, ""},
		{"free text or truncated then valid", []any{nil, []int{1}}, 1, ""},
		{"invalid twice", []any{[]int{0, 3}, []int{7}}, 0, "verify_tool_indices"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					Tools    []struct{ Name string }
					Messages []struct{ Content string }
				}
				if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload.Tools) != 1 || payload.Tools[0].Name != verifyArchiveTool || len(payload.Messages) != 1 {
					t.Error("review needs a dedicated tool")
					return
				}
				var input []archiveCitation
				if json.Unmarshal([]byte(payload.Messages[0].Content), &input) != nil || len(input) != 2 || input[0].Index != 1 || input[1].Index != 2 {
					t.Error("missing explicit candidate indices")
					return
				}
				if calls >= len(tc.decisions) {
					t.Error("unexpected extra verification")
					return
				}
				decision := tc.decisions[calls]
				calls++
				if decision == nil {
					fmt.Fprint(w, `{"stop_reason":"max_tokens","content":[{"type":"text","text":"[1,2]"}]}`)
					return
				}
				writeArchiveDecision(t, w, "claude", decision)
			}))
			defer srv.Close()
			p := extractionModel{provider: "claude", endpoint: srv.URL, headers: http.Header{}}
			results, err := p.reviewArchiveBatch(context.Background(), "review", docs)
			if tc.fail != "" {
				if err == nil || err.Error() != tc.fail || len(results) > 0 {
					t.Fatalf("wanted fail-closed %s, got %v", tc.fail, err)
				}
				return
			}
			if err != nil || calls != len(tc.decisions) {
				t.Fatalf("invalid verification: %v %d calls", err, calls)
			}
			if tc.wantIndex == 0 {
				if len(results) != 0 {
					t.Fatal("rejected result accepted")
				}
				return
			}
			if len(results) != 1 || !results[0].Reviewed || results[0].Title != docs[tc.wantIndex-1].Candidate.Title {
				t.Fatalf("unexpected reviewed results %+v", results)
			}
		})
	}
}

func TestArchiveInvalidCompletionCannotAcknowledgeMissingCoverage(t *testing.T) {
	srv := archiveTestGateway(t, "claude", func(w archiveWindow) any { return map[string]any{"finished": true, "candidates": []any{}} }, acceptAll)
	defer srv.Close()
	p := extractionModel{provider: "claude", endpoint: srv.URL, headers: http.Header{}, model: "test"}
	got, cov, e := p.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{"review.md": "A reusable method with actual evidence."})})
	if e == nil || cov != nil || len(got) != 0 {
		t.Fatal("accepted an unreviewed window")
	}
}

func TestArchiveDeltaHidesUnchangedFilesAndRejectsAdjacentUnchangedQuote(t *testing.T) {
	const path = "reports/签收.md"
	const excluded = "backup/原文备份.md"
	const outside = "Outside this archive edit."
	const unchanged = "The spring campaign always uses the original route."
	const change = "The winter campaign uses a 35 gram threshold after weighing twice."
	intro := strings.Repeat("无关", 4000) + unchanged + "\n"
	raw := reviewArchiveZIP(t, map[string]string{path: intro + change, excluded: outside})
	delta := &protocol.MemoryArchiveDelta{Paths: []string{path}, Ranges: map[string][]protocol.MemoryArchiveRange{path: {{Start: int64(len(intro)), End: int64(len(intro) + len(change))}}}}
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			var step int
			server := archiveTestGateway(t, provider, func(w archiveWindow) any {
				step++
				if w.Path != path || len(w.Changes) == 0 || !strings.Contains(w.Text, change) || strings.Contains(w.Text, strings.Repeat("无关", 256)) || strings.Contains(w.Text, outside) {
					t.Fatal("unscoped or unfocused window")
				}
				good := protocol.MemoryExtractionCandidate{Title: "Winter review", Summary: "Check after weighing twice", Content: change, Evidence: change, SourcePath: path}
				adjacent := good
				adjacent.Title = "Wrong candidate title"
				adjacent.Content = unchanged
				adjacent.Evidence = unchanged
				outsideCandidate := good
				outsideCandidate.SourcePath = excluded
				outsideCandidate.Content = outside
				outsideCandidate.Evidence = outside
				return recordWindow(adjacent, outsideCandidate, good)
			}, func(docs []archiveCitation) []int {
				step++
				if len(docs) != 1 || docs[0].Candidate.Title != "Winter review" {
					t.Error("incorrect evidence scope")
				}
				return acceptAll(docs)
			})
			defer server.Close()
			p := extractionModel{provider: provider, model: "test", headers: http.Header{}, endpoint: server.URL}
			res, err := p.extractUpload(context.Background(), protocol.MemoryExtractionCommand{Archive: raw, ArchiveDelta: delta})
			if err != nil || len(res) != 1 || step != 2 || res[0].Evidence != change || !res[0].Reviewed {
				t.Fatalf("expected only changed evidence, steps=%d, result count=%d, err=%v", step, len(res), err)
			}
		})
	}
}

func TestArchiveAdaptiveReviewResumesSameDocumentAtFailedOffset(t *testing.T) {
	for _, mode := range []string{"size", "dense"} {
		t.Run(mode, func(t *testing.T) {
			text := strings.Repeat("交接记录。", 400)
			confirmed, calls := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Messages []struct{ Content string } }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 1 {
					t.Error("invalid request")
					return
				}
				var window archiveWindow
				if err := json.Unmarshal([]byte(req.Messages[0].Content), &window); err != nil {
					t.Error(err)
					return
				}
				calls++
				if window.Offset != int64(confirmed) {
					t.Errorf("resumed at %d, expected %d", window.Offset, confirmed)
				}
				if calls == 1 && mode == "size" {
					http.Error(w, "request size", http.StatusRequestEntityTooLarge)
					return
				}
				disposition := "no_reusable_knowledge"
				if calls == 1 {
					disposition = "needs_smaller_window"
				} else {
					if calls == 2 && len(window.Text) > reviewBytes/2 {
						t.Error("same costly request repeated")
					}
					confirmed += len(window.Text)
				}
				json.NewEncoder(w).Encode(map[string]any{"stop_reason": "tool_use", "content": []any{map[string]any{"type": "tool_use", "name": recordArchiveTool, "input": map[string]any{"disposition": disposition, "candidates": []any{}}}}})
			}))
			defer server.Close()
			p := extractionModel{provider: "claude", model: "mock", endpoint: server.URL, headers: http.Header{}}
			got, cov, err := p.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{"nested/review.md": text})})
			if err != nil || len(got) != 0 || confirmed != len(text) || !slices.Equal(cov.Reviewed, []string{"nested/review.md"}) {
				t.Fatalf("coverage %v, bytes %d/%d, err %v", cov, confirmed, len(text), err)
			}
		})
	}
}

func TestArchiveMinimumWindowCannotBeAbandonedByASplitRequest(t *testing.T) {
	if strings.Contains(fmt.Sprint(archiveRecordTool(false).schema), "needs_smaller_window") {
		t.Fatal("offered an impossible split")
	}
	const quote = "The receipt is only counted after the store confirms the transfer."
	n := 0
	srv := archiveTestGateway(t, "claude", func(w archiveWindow) any {
		n++
		if n == 1 {
			return map[string]any{"disposition": "needs_smaller_window", "candidates": []any{}}
		}
		return recordWindow(protocol.MemoryExtractionCandidate{Title: "Store receipt", Summary: "Before crediting funds", Content: quote, Evidence: quote})
	}, acceptAll)
	defer srv.Close()
	p := extractionModel{provider: "claude", model: "test", headers: http.Header{}, endpoint: srv.URL}
	entries, cov, e := p.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{"review.md": quote})})
	if e != nil || len(entries) != 1 || !slices.Equal(cov.Reviewed, []string{"review.md"}) {
		t.Fatalf("entries=%d coverage=%v err=%v", len(entries), cov, e)
	}
}

func TestArchiveVerifiedResultLimitIsExplicitAndAtomic(t *testing.T) {
	srv := archiveTestGateway(t, "claude", nil, acceptAll)
	defer srv.Close()
	model := extractionModel{provider: "claude", model: "fixed", endpoint: srv.URL, headers: http.Header{}}
	var candidates []protocol.MemoryExtractionCandidate
	var body strings.Builder
	for i := 1; i <= 101; i++ {
		q := fmt.Sprintf("Warehouse receiving procedure number %03d requires signed confirmation.", i)
		body.WriteString(q + "\n")
		candidates = append(candidates, protocol.MemoryExtractionCandidate{Title: q, Summary: q, Content: q, Evidence: q, SourcePath: "review.md"})
	}
	z, e := uploadarchive.Open(reviewArchiveZIP(t, map[string]string{"review.md": body.String()}))
	if e != nil {
		t.Fatal(e)
	}
	got, e := model.reviewArchive(context.Background(), "fixed", z, candidates[:100], nil, 100, nil, false)
	if e != nil || len(got) != 100 {
		t.Fatalf("exact capacity: %d, %v", len(got), e)
	}
	got, e = model.reviewArchive(context.Background(), "fixed", z, candidates, nil, 100, nil, false)
	if !errors.Is(e, archiveResultLimit) || len(got) != 0 {
		t.Fatalf("expected terminal quota error without partial results, got %d, %v", len(got), e)
	}
	got, e = model.reviewArchive(context.Background(), "fixed", z, candidates, nil, 512, nil, false)
	if e != nil || len(got) != 101 {
		t.Fatalf("negotiated library capacity: %d, %v", len(got), e)
	}

}

func TestArchiveEvidenceBatchesBoundedOrderedAndCancelable(t *testing.T) {
	const path = "report.md"
	var candidates []protocol.MemoryExtractionCandidate
	var lines []string
	for i := range 36 {
		line := fmt.Sprintf("The source establishes independent finding number %02d.", i)
		lines = append(lines, line)
		candidates = append(candidates, protocol.MemoryExtractionCandidate{Title: line, Summary: line, Content: line, Evidence: line, SourcePath: path})
	}
	z, err := uploadarchive.Open(reviewArchiveZIP(t, map[string]string{path: strings.Join(lines, "\n")}))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"out of order", "sibling failed", "foreground preempted"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			first, second, third := make(chan struct{}), make(chan struct{}), make(chan struct{})
			stopped := make(chan struct{}, 2)
			var active, total atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if active.Add(1) > 2 {
					t.Error("verification exceeded the two available slots")
				}
				defer active.Add(-1)
				total.Add(1)
				var req struct{ Messages []struct{ Content string } }
				var batch []archiveCitation
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 1 || json.Unmarshal([]byte(req.Messages[0].Content), &batch) != nil || len(batch) != 12 {
					t.Error("invalid verification input")
					return
				}
				switch batch[0].Candidate.Title {
				case candidates[0].Title:
					close(first)
					select {
					case <-second:
					case <-ctx.Done():
						return
					}
					switch mode {
					case "out of order":
						select {
						case <-third:
						case <-ctx.Done():
							return
						}
					case "sibling failed":
						http.Error(w, "provider error", http.StatusBadRequest)
						return
					default:
						cancel()
						<-r.Context().Done()
						stopped <- struct{}{}
						return
					}
				case candidates[12].Title:
					close(second)
					select {
					case <-first:
					case <-ctx.Done():
					}
					if mode != "out of order" {
						<-r.Context().Done()
						stopped <- struct{}{}
						return
					}
				case candidates[24].Title:
					close(third)
					if mode != "out of order" {
						t.Error("scheduled a new inference after cancellation")
					}
				default:
					t.Error("unexpected batch index")
					return
				}
				writeArchiveDecision(t, w, "claude", acceptAll(batch))
			}))
			defer srv.Close()
			p := extractionModel{provider: "claude", model: "test", endpoint: srv.URL, headers: http.Header{}}
			got, e := p.reviewArchive(ctx, p.model, z, candidates, nil, 100, nil, false)
			if mode == "out of order" {
				if e != nil || len(got) != len(candidates) {
					t.Fatalf("verified=%d error=%v", len(got), e)
				}
				for i, v := range got {
					if v.Title != candidates[i].Title || !v.Reviewed {
						t.Fatal("out-of-order result")
					}
				}
				return
			}
			if e == nil || len(got) != 0 || total.Load() != 2 {
				t.Fatalf("partial or unbounded result: calls=%d entries=%d error=%v", total.Load(), len(got), e)
			}
			wantStops := 1
			if mode == "foreground preempted" {
				wantStops = 2
			}
			for range wantStops {
				select {
				case <-stopped:
				case <-time.After(time.Second):
					t.Fatal("an in-flight sibling outlived cancellation")
				}
			}
		})
	}
}

func TestStructuredArchiveRecoversOmittedRowsAfterIndependentReview(t *testing.T) {
	const count = "- **Routing (27 entries)**: inbound, forwarding, transit, and returns."
	const tree = "Structure: plant → line → station; 8 plants observed in snapshot Q."
	const defect = "| Terminal confirmation spins | Duplicate receipt | Read the original receipt before retrying |"
	const unsupported = "| Sensor check | A conjecture about drift, still unverified |"
	const sensitive = "| Account | login name is unshared_example |"
	const privateRow = "| On-call contact | operator_private |"
	const fenced = "| Prototype count | 845 prototype widgets |"
	source := strings.Join([]string{
		"# Snapshot Q", "## Topology", count, tree,
		"## Failure catalog", "| Symptom | Cause | Resolution |", "|---|---|---|", defect, unsupported, sensitive,
		"```md", "## Fake heading inside example", fenced, "```",
		"## Duty", "| Role | Account |", "|---|---|", privateRow,
	}, "\n")
	seen := map[string]bool{}
	srv := archiveTestGateway(t, "claude", func(w archiveWindow) any {
		// This provider explicitly dismisses everything; source-shaped recovery
		// must still discover independent reference/incident candidates.
		ids := make([]int, len(w.Sections))
		for i := range ids {
			ids[i] = i + 1
		}
		return map[string]any{"candidates": []any{}, "disposition": "context_only", "skipped_sections": ids}
	}, func(docs []archiveCitation) []int {
		var accepted []int
		for _, doc := range docs {
			line := doc.Candidate.Evidence
			seen[line] = true
			if !strings.HasPrefix(doc.Heading, "Snapshot Q /") || doc.Candidate.Summary != doc.Heading || !strings.Contains(doc.Context, line) || !strings.Contains(doc.Candidate.Content, line) || doc.Candidate.Reviewed {
				t.Error("proposal lacks grounded scope")
			}
			if line != unsupported {
				accepted = append(accepted, doc.Index)
			}
		}
		return accepted
	})
	defer srv.Close()
	model := extractionModel{provider: "claude", model: "fixture", endpoint: srv.URL, headers: http.Header{}}
	got, receipt, err := model.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{"nested/summary.md": source})})
	if err != nil || !receipt.Detailed || len(got) != 3 || len(seen) != 4 || seen[sensitive] || seen[privateRow] || seen[fenced] || !seen[unsupported] {
		t.Fatalf("reviewed %v, got %d entries, err %v", seen, len(got), err)
	}
	for _, c := range got {
		if !c.Reviewed || !slices.Contains([]string{count, tree, defect}, c.Evidence) {
			t.Fatalf("unsupported row persisted: %q", c.Title)
		}
	}
}

func TestIncompleteDenseWindowReviewsEachSection(t *testing.T) {
	const first = "The handover requires the receiving team to count sealed cartons."
	const second = "Routing remains provisional until the store signs the transfer receipt."
	source := "## Intake\n" + first + "\n## Dispatch\n" + second
	calls := 0
	srv := archiveTestGateway(t, "claude", func(w archiveWindow) any {
		calls++
		candidates := []protocol.MemoryExtractionCandidate{{Title: "Handover", Summary: "Intake", Content: first, Evidence: first}}
		if calls > 1 {
			candidates = append(candidates, protocol.MemoryExtractionCandidate{Title: "Dispatch", Summary: "Which receipt to check", Content: second, Evidence: second})
		}
		return recordWindow(candidates...)
	}, acceptAll)
	defer srv.Close()
	model := extractionModel{provider: "claude", model: "fixture", endpoint: srv.URL, headers: http.Header{}}
	got, cov, err := model.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{"review.md": source})})
	if err != nil || calls != 2 || len(got) != 2 || !cov.Detailed {
		t.Fatalf("calls=%d findings=%d err=%v", calls, len(got), err)
	}
}

func TestScopedArchiveCitationRejectsRepeatedQuoteAcrossActivities(t *testing.T) {
	const repeated = "Confirm the release only when the accepted receipt is present."
	const verified = "In the second activity, wait until both deliveries have independent receipts."
	source := "## Spring\n" + repeated + "\n## Winter\n" + repeated + "\n" + verified
	srv := archiveTestGateway(t, "claude", func(w archiveWindow) any {
		return map[string]any{"candidates": []protocol.MemoryExtractionCandidate{
			{Title: "Winter claim", Summary: "For winter transfers", Content: repeated, Evidence: repeated},
			{Title: "Both receipts", Summary: "In winter", Content: verified, Evidence: verified},
		}, "disposition": "findings", "skipped_sections": []int{1}}
	}, func(docs []archiveCitation) []int {
		if len(docs) != 1 || docs[0].Candidate.Evidence != verified || strings.Contains(docs[0].Context, "Spring") || docs[0].Heading != "Winter" {
			t.Errorf("crossed section evidence: %v", docs)
		}
		return acceptAll(docs)
	})
	defer srv.Close()
	model := extractionModel{provider: "claude", model: "fixture", endpoint: srv.URL, headers: http.Header{}}
	got, _, err := model.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{"summary.md": source})})
	if err != nil || len(got) != 1 || got[0].Evidence != verified {
		t.Fatalf("ambiguous citation persisted, %v %v", got, err)
	}
}

func TestSingleGroundedRowKeepsEditableDetailWithoutDuplicateCard(t *testing.T) {
	const row = "| Overnight dispatch | 24 bins | Recount overflow and reconcile the two ledgers |"
	const quote = "Recount overflow"
	const header = "| Process | Count | Verification |"
	source := "# Site Q\n## Dispatch\n" + header + "\n|---|---|---|\n" + row
	srv := archiveTestGateway(t, "claude", func(w archiveWindow) any {
		return recordWindow(protocol.MemoryExtractionCandidate{Title: "Dispatch verification", Summary: "At the end of the shift", Content: "Recount overflow before dispatch.", Evidence: quote})
	}, func(docs []archiveCitation) []int {
		if len(docs) != 1 || docs[0].Candidate.Evidence != row || !strings.Contains(docs[0].Candidate.Content, header) || !strings.Contains(docs[0].Candidate.Content, "Site Q / Dispatch") || !strings.Contains(docs[0].Candidate.Content, "24 bins") {
			t.Fatal("did not independently verify one complete card")
		}
		return acceptAll(docs)
	})
	defer srv.Close()
	model := extractionModel{provider: "claude", model: "fixture", endpoint: srv.URL, headers: http.Header{}}
	got, _, err := model.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{"review.md": source})})
	if err != nil || len(got) != 1 || got[0].Title != "Dispatch verification" || !strings.Contains(got[0].Content, "reconcile the two ledgers") {
		t.Fatalf("duplicate or missing detail: %v %v", got, err)
	}
}

func TestDenseStructuredRowsBypassGenerationAndReachVerification(t *testing.T) {
	const q = "A reopened transfer needs both signed receipts before it can close."
	body := "# Receiving totals\n| Station | Count |\n|---|---|\n"
	for i := range 20 {
		body += fmt.Sprintf("| Shipping station %02d | %d confirmed receipts |\n", i, i+3)
	}
	body += "\n## Reopened transfers\n" + q
	raw := reviewArchiveZIP(t, map[string]string{"report.md": body})
	t.Setenv("TMPDIR", t.TempDir()+"/no-write") // no backing archive survives a hard kill
	var visited, kept atomic.Int32
	srv := archiveTestGateway(t, "claude", func(w archiveWindow) any {
		visited.Add(1)
		if strings.Contains(w.Text, "Shipping station") || !strings.Contains(w.Text, q) {
			t.Error("unneeded rewrite or lost prose")
		}
		ids := []int{}
		for _, s := range w.Sections {
			if s.Heading != "Receiving totals / Reopened transfers" {
				ids = append(ids, s.ID)
			}
		}
		return map[string]any{"disposition": "findings", "skipped_sections": ids, "candidates": []protocol.MemoryExtractionCandidate{{Title: "Reopen a transfer", Summary: "Before closing", Content: q, Evidence: q}}}
	}, func(docs []archiveCitation) []int {
		b, _ := json.Marshal(docs)
		if len(docs) > 12 || len(b) > 40<<10 {
			t.Error("verification request exceeds bounded batch")
		}
		kept.Add(int32(len(docs)))
		return acceptAll(docs)
	})
	defer srv.Close()
	model := extractionModel{provider: "claude", model: "fixture", endpoint: srv.URL, headers: http.Header{}}
	got, _, err := model.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: raw})
	if err != nil || visited.Load() != 1 || kept.Load() != 21 || len(got) != 21 {
		t.Fatalf("model review=%d verified=%d delivered=%d err=%v", visited.Load(), kept.Load(), len(got), err)
	}
}
