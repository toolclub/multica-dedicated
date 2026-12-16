package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func writePiExtractionConfig(t *testing.T, home, name string, value any) {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, name), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func piExtractionProviderFixture(endpoint, model string) map[string]any {
	return map[string]any{
		"baseUrl": endpoint + "/v1", "api": "openai-completions",
		"models": []map[string]any{{"id": model, "maxTokens": 4096, "compat": map[string]any{"maxTokensField": "max_completion_tokens"}}},
	}
}

func TestPiExtractionResolvesOwnConfiguredModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", home)
	t.Setenv("PI_TEST_API_KEY", "test-credential")
	writePiExtractionConfig(t, home, "models.json", map[string]any{"providers": map[string]any{
		"first":  piExtractionProviderFixture("https://one.example", "vendor/model"),
		"second": piExtractionProviderFixture("https://two.example", "vendor/model"),
		"helper": piExtractionProviderFixture("https://helper.example", "helper-model"),
	}})
	writePiExtractionConfig(t, home, "settings.json", map[string]string{"defaultProvider": "second", "defaultModel": "vendor/model"})
	writeAuth := func(key string) {
		writePiExtractionConfig(t, home, "auth.json", map[string]map[string]string{
			"first": {"type": "api_key", "key": "${PI_TEST_API_KEY}"}, "second": {"type": "api_key", "key": key},
			"helper": {"type": "api_key", "key": "!ignored-command"},
		})
	}
	writeAuth("second-credential")
	catalog, ok := extractionProvider("pi", "")
	if !ok {
		t.Fatal("Pi connection not discovered")
	}
	for selector, endpoint := range map[string]string{
		"": "https://two.example/v1/chat/completions", "default": "https://two.example/v1/chat/completions",
		"first/vendor/model": "https://one.example/v1/chat/completions", "second/vendor/model": "https://two.example/v1/chat/completions",
	} {
		target, ok := catalog.catalog.selectModel(selector)
		if !ok || target.endpoint != endpoint || target.model != "vendor/model" {
			t.Fatalf("wrong Pi destination for %q", selector)
		}
	}
	for _, selector := range []string{"unknown/vendor/model", "vendor/model", "helper/helper-model"} {
		if _, ok := catalog.catalog.selectModel(selector); ok {
			t.Fatalf("selected an unavailable or ambiguous model: %s", selector)
		}
	}
	override, _ := extractionProvider("pi", "first/vendor/model")
	target, _ := override.catalog.selectModel("")
	if target.headers.Get("Authorization") != "Bearer test-credential" || override.route() == catalog.route() {
		t.Fatal("configured default or its own credential not reflected in the route")
	}
	writeAuth("rotated-credential")
	rotated, _ := extractionProvider("pi", "")
	if rotated.route() == catalog.route() {
		t.Fatal("credential rotation did not invalidate outstanding jobs")
	}
}

func TestPiUploadExtractionUsesBoundModelForZIPAndMarkdown(t *testing.T) {
	const quote = "Warehouse receipts are verified against the printed label before dispatch."
	const model = "deepseek-v4-pro"
	var records, verifies atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model      string
			ToolChoice string `json:"tool_choice"`
			TokenLimit int    `json:"max_completion_tokens"`
			Tools      []struct {
				Type     string
				Function struct {
					Name       string
					Parameters map[string]any
				}
			}
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error("invalid chat-completions payload")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer pro-fixture" ||
			request.Model != model || request.ToolChoice != "auto" || request.TokenLimit != 4096 ||
			len(request.Tools) != 1 || request.Tools[0].Type != "function" || len(request.Tools[0].Function.Parameters) == 0 ||
			len(request.Messages) != 2 || request.Messages[0].Role != "system" || request.Messages[1].Role != "user" {
			t.Error("unexpected Pi wire protocol or routing")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		name := request.Tools[0].Function.Name
		var arguments any
		switch name {
		case recordArchiveTool:
			records.Add(1)
			arguments = map[string]any{"disposition": "findings", "candidates": []protocol.MemoryExtractionCandidate{
				{Title: "Verify printed label", Summary: "Before warehouse dispatch", Content: quote, Evidence: quote},
			}}
		case verifyArchiveTool:
			verifies.Add(1)
			arguments = map[string]any{"accepted_indices": []int{1}}
		default:
			t.Errorf("unexpected structured tool %q", name)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		args, _ := json.Marshal(arguments)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
				"type": "function", "function": map[string]string{"name": name, "arguments": string(args)},
			}}},
		}}})
	}))
	defer gateway.Close()

	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", home)
	writePiExtractionConfig(t, home, "models.json", map[string]any{"providers": map[string]any{
		"seeyon-v8-pro": piExtractionProviderFixture(gateway.URL, model),
		"default-route": piExtractionProviderFixture("http://localhost:1", "default-model"),
	}})
	writePiExtractionConfig(t, home, "settings.json", map[string]string{"defaultProvider": "default-route", "defaultModel": "default-model"})
	writePiExtractionConfig(t, home, "auth.json", map[string]map[string]string{
		"seeyon-v8-pro": {"type": "api_key", "key": "pro-fixture"}, "default-route": {"type": "api_key", "key": "other-fixture"},
	})
	p, ok := extractionProvider("pi", "")
	if !ok {
		t.Fatal("official scenario model fixture not configured")
	}
	for _, filename := range []string{"nested/receiving.md", "review.md"} {
		t.Run(filename, func(t *testing.T) {
			id := uuid.NewString()
			cmd := protocol.MemoryExtractionCommand{ID: id, ClaimToken: "lease", Model: "seeyon-v8-pro/" + model, Route: p.route(), DetailedReview: true, ExpiresAt: time.Now().Add(3 * time.Minute).UnixMilli()}
			zipUpload := filename != "review.md"
			if zipUpload {
				cmd.Archive = reviewArchiveZIP(t, map[string]string{filename: "# Printed label\n\n" + quote})
			} else {
				cmd.DocumentName, cmd.Source = filename, "# Printed label\n\n"+quote
			}
			reports := make(chan protocol.MemoryExtractionReport, 1)
			route := "/api/daemon/runtimes/pi-runtime/upload-extractions/" + id
			control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case route + "/claim":
					_ = json.NewEncoder(w).Encode(cmd)
				case route + "/report":
					var result protocol.MemoryExtractionReport
					if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
						t.Error(err)
					}
					reports <- result
					_, _ = w.Write([]byte(`{"ok":true}`))
				default:
					t.Errorf("incorrect claim or report destination: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer control.Close()
			d := &Daemon{client: NewClient(control.URL), runtimeIndex: map[string]Runtime{"pi-runtime": {ID: "pi-runtime", Provider: "pi"}}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			d.startMemoryExtraction(ctx, "pi-runtime", nil, []string{id})
			select {
			case report := <-reports:
				if report.ErrorCode != "" || len(report.Candidates) != 1 || !report.Candidates[0].Reviewed ||
					report.Candidates[0].Evidence != quote {
					t.Fatalf("no verified evidence: %+v", report)
				}
				if zipUpload && (report.ArchiveCoverage == nil || !report.ArchiveCoverage.Detailed || report.Candidates[0].SourcePath != filename) {
					t.Fatalf("missing ZIP coverage or file attribution: %+v", report)
				}
				if !zipUpload && !report.DocumentReviewed {
					t.Fatal("missing standalone document review receipt")
				}
			case <-ctx.Done():
				t.Fatal("Pi upload did not claim and report")
			}
		})
	}
	if records.Load() != 2 || verifies.Load() != 2 {
		t.Fatalf("expected independent evidence checks: record=%d verify=%d", records.Load(), verifies.Load())
	}
}
