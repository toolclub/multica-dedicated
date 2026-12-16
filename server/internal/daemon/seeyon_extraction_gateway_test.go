package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestExtractionThrottleRetriesIdenticalLargeWindow(t *testing.T) {
	var calls int
	var first string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 1 {
			t.Error("missing tool input")
			return
		}
		calls++
		if calls == 1 {
			first = req.Messages[0].Content
			w.Header().Set("Retry-After", "0")
			http.Error(w, "private rate-limit body", 429)
			return
		}
		if first != req.Messages[0].Content {
			t.Error("rate-limited request changed the source window")
		}
		json.NewEncoder(w).Encode(map[string]any{"stop_reason": "tool_use", "content": []any{map[string]any{"type": "tool_use", "name": recordArchiveTool, "input": recordWindow()}}})
	}))
	defer server.Close()
	p := extractionModel{provider: "claude", endpoint: server.URL, model: "model", headers: http.Header{}}
	_, _, err := p.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{"private-file.md": strings.Repeat("large-window ", 200)})})
	if err != nil || calls != 2 {
		t.Fatalf("same-window retry calls=%d, err=%v", calls, err)
	}
}

func TestExtractionBackoffCancelsPromptly(t *testing.T) {
	sent := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(503)
		if n == 1 {
			close(sent)
		}
	}))
	defer srv.Close()
	p := extractionModel{endpoint: srv.URL, headers: http.Header{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, e := p.postExtraction(ctx, map[string]any{}); result <- e }()
	<-sent
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
			t.Fatalf("unexpected retry after cancellation, calls %d", calls.Load())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("model backoff ignored foreground cancellation")
	}
}

func TestExtractionProviderDiagnosticsSafeAndTerminal(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		status     int
		response   string
	}{
		{"bad request", "http", 400, "super-private-provider-body"},
		{"unauthorized", "http", 401, "super-private-provider-body"},
		{"provider declined", "provider_declined", 200, `{"stop_reason":"refusal","content":[]}`},
		{"oversized body", "response_too_large", 200, strings.Repeat("q", (128<<10)+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.response)
			}))
			defer srv.Close()
			p := extractionModel{provider: "claude", model: "m", endpoint: srv.URL + "/super-private-path", headers: http.Header{"Authorization": []string{"super-private-key"}}}
			_, _, err := p.extractCoveredArchive(context.Background(), protocol.MemoryExtractionCommand{Archive: reviewArchiveZIP(t, map[string]string{"private-document.md": "one private paragraph"})})
			var upstream *extractionProviderFailure
			if !errors.As(err, &upstream) || upstream.Kind != tc.kind || calls != 1 {
				t.Fatalf("wrong diagnostic class, calls=%d err=%v", calls, err)
			}
			if tc.status != 200 && upstream.Status != tc.status {
				t.Fatal("lost provider HTTP status")
			}
			if strings.Contains(upstream.Error(), "super-private") || strings.Contains(err.Error(), "super-private") || strings.Contains(upstream.Error(), srv.URL) {
				t.Fatal("provider diagnostic disclosed private value")
			}
		})
	}
}

func TestExtractionRetriesTruncatedHTTPRead(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Content-Length", "800")
			fmt.Fprint(w, "incomplete")
			return
		}
		fmt.Fprint(w, "complete")
	}))
	defer srv.Close()
	p := extractionModel{endpoint: srv.URL, headers: http.Header{}}
	bytes, err := p.postExtraction(context.Background(), map[string]any{})
	if err != nil || string(bytes) != "complete" || calls != 2 {
		t.Fatalf("failed to recover truncated body: %v, calls=%d", err, calls)
	}
}

func TestExtractionRetryAfterAndStatusBoundaries(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, tc := range []struct {
		raw     string
		delay   time.Duration
		allowed bool
	}{
		{"", time.Second, true}, {"5", 5 * time.Second, true}, {now.Add(10 * time.Second).Format(http.TimeFormat), 10 * time.Second, true}, {"61", 0, false},
	} {
		d, ok := extractionRetryDelay(tc.raw, 0, now)
		if ok != tc.allowed || (ok && d != tc.delay) {
			t.Fatal("invalid bounded Retry-After")
		}
	}
	for _, s := range []int{408, 429, 500, 502, 503, 504} {
		if !transientExtractionHTTP(s) {
			t.Fatalf("status %d must be retried", s)
		}
	}
	for _, s := range []int{400, 401, 403, 404, 413, 422} {
		if transientExtractionHTTP(s) {
			t.Fatalf("status %d must be terminal for an unchanged request", s)
		}
	}
}

func TestVerificationShrinksOnlyOverlargeRequests(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var payload struct{ Messages []struct{ Content string } }
		var docs []archiveCitation
		if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload.Messages) != 1 || json.Unmarshal([]byte(payload.Messages[0].Content), &docs) != nil {
			t.Error("missing review input")
			return
		}
		if len(docs) == 3 {
			w.WriteHeader(413)
			return
		}
		for i, d := range docs {
			if d.Index != i+1 {
				t.Error("incorrect split review index")
			}
		}
		writeArchiveDecision(t, w, "claude", []int{len(docs)})
	}))
	defer srv.Close()
	p := extractionModel{provider: "claude", model: "model", endpoint: srv.URL, headers: http.Header{}}
	docs := []archiveCitation{{Index: 1, Candidate: protocol.MemoryExtractionCandidate{Title: "A"}}, {Index: 2, Candidate: protocol.MemoryExtractionCandidate{Title: "B"}}, {Index: 3, Candidate: protocol.MemoryExtractionCandidate{Title: "C"}}}
	got, err := p.reviewArchiveBatch(context.Background(), "model", docs)
	if err != nil || calls != 3 || len(got) != 2 || got[0].Title != "A" || got[1].Title != "C" {
		t.Fatal("oversize recovery lost original source identity")
	}
}
