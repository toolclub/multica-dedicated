package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestReasoningRouteMustStillCallExpectedReviewTool(t *testing.T) {
	for _, tc := range []struct {
		name, code, message string
		answer, allowRetry  bool
	}{
		{"reasoning mode uses a tool after compatibility retry", "invalid_request_error", "Thinking mode does not support this tool_choice: required.", true, true},
		{"reasoning mode replies with text", "invalid_request_error", "Thinking mode does not support this tool_choice: required.", false, true},
		{"other invalid request", "invalid_request_error", "Input field is malformed.", true, false},
		{"declined response", "content_filter", "Tool choice unavailable in thinking mode.", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var original map[string]any
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
					t.Error(e)
					return
				}
				calls++
				if calls == 1 {
					if body["tool_choice"] != "required" {
						t.Error("first call changed its default")
					}
					delete(body, "tool_choice")
					original = body
					w.WriteHeader(400)
					json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": tc.code, "type": tc.code, "message": tc.message}})
					return
				}
				if calls != 2 || body["tool_choice"] != "auto" {
					t.Error("unbounded or unexpected tool-choice request")
					w.WriteHeader(400)
					return
				}
				delete(body, "tool_choice")
				if !reflect.DeepEqual(body, original) {
					t.Error("compatibility retry changed evidence, tool or model")
				}
				if tc.answer {
					writeArchiveDecision(t, w, "codex", []int{1})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": "I checked it."}}}}})
			}))
			defer srv.Close()
			m := extractionModel{provider: "codex", model: "fixed", endpoint: srv.URL}
			tool := archiveTool{name: verifyArchiveTool, description: "Check proposals", schema: toolObject(map[string]any{"accepted_indices": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}}, "accepted_indices")}
			got, e := m.archiveToolTurn(context.Background(), "fixed", "Select supported proposals using the provided tool.", []archiveTool{tool}, []archiveCitation{{Index: 1}}, 8192)
			if calls != map[bool]int{true: 2, false: 1}[tc.allowRetry] || (e == nil) != (tc.allowRetry && tc.answer) {
				t.Fatalf("calls=%d err=%v", calls, e)
			}
			if e == nil && (len(got) != 1 || got[0].Name != verifyArchiveTool) {
				t.Fatal("plain text received as a verified decision")
			}
		})
	}
}

func TestUnsupportedRequiredToolChoiceDoesNotExposeProviderBody(t *testing.T) {
	const privateDetail = "synthetic_upstream_detail"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": "invalid_request_error", "message": "Reasoning mode does not support forced tool_choice. " + privateDetail}})
	}))
	defer srv.Close()
	p := extractionModel{provider: "codex", endpoint: srv.URL}
	_, err := p.postExtraction(context.Background(), map[string]any{"tool_choice": "required"})
	var upstream *extractionProviderFailure
	if !errors.As(err, &upstream) || upstream.Kind != unsupportedRequiredToolChoice || upstream.Status != 400 || strings.Contains(err.Error(), privateDetail) {
		t.Fatal("failed to classify the parameter error safely")
	}
	for _, msg := range []string{
		`{"error":{"type":"invalid_request_error","message":"tool_choice denied by policy"}}`,
		`{"error":{"type":"invalid_request_error","message":"Thinking mode supports required tool_choice; max_output_tokens is invalid."}}`,
		`{"error":{"type":"invalid_request_error","message":"Thinking mode does not support this tool_choice due to a content policy violation."}}`,
		`{"error":{"type":"invalid_request_error","param":"input","message":"Thinking mode does not support this tool_choice."}}`,
		`{"error":{"type":"authentication_error","message":"Reasoning does not support tool_choice"}}`,
		`{"error":{"type":"invalid_request_error","code":"content_filter","message":"Reasoning does not support tool_choice"}}`,
		`{"error":{"type":"invalid_request_error","message":"Reasoning mode does not support this tool_choice."}}` + strings.Repeat(" ", 4096),
	} {
		if rejectsRequiredReasoningTool(strings.NewReader(msg)) {
			t.Fatal("accepted unrelated or oversized provider error")
		}
	}
}
