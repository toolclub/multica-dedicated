package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestUploadExtractionResolvesConfiguredClaudeDefault(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "fixture")
	t.Setenv("ANTHROPIC_BASE_URL", "https://model.invalid")
	t.Setenv("ANTHROPIC_MODEL", "")
	t.Setenv("ANTHROPIC_DEFAULT_SONNET_MODEL", "tenant-default")
	p, ok := extractionProvider("claude", "")
	if !ok || p.model != "tenant-default" {
		t.Fatal("configured default not selected")
	}
	t.Setenv("ANTHROPIC_DEFAULT_SONNET_MODEL", "changed-default")
	q, ok := extractionProvider("claude", "")
	if !ok || q.route() == p.route() {
		t.Fatal("changed default not reflected in provider identity")
	}
}

func TestUploadExtractionFetchesOnlyAIReviewedGroundedProblems(t *testing.T) {
	const quote1 = "导出超时后先按批次号查询，再重试一次。"
	const quote2 = "对账只认成功回执，不把处理中订单计入差额。"
	source := "这周有两件事。" + quote1 + "另外，" + quote2 + " 一个猜测是内存不足。"
	proposed := []protocol.MemoryExtractionCandidate{
		{Title: "导出超时", Summary: "重试前确认批次状态", Content: quote1, Evidence: quote1, Reviewed: true},
		{Title: "计费对账", Summary: "用成功回执识别差额", Content: quote2, Evidence: quote2},
		{Title: "内存不足", Summary: "诊断超时", Content: "导出超时是内存不足。", Evidence: "一个猜测是内存不足。"},
	}
	answer, _ := json.Marshal(map[string]any{"candidates": proposed})
	calls := 0
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			System   string
			Messages []struct{ Content string }
			Tools    json.RawMessage
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 1 || req.Tools != nil {
			t.Error("unexpected request")
			return
		}
		calls++
		var input struct {
			Document   string
			Candidates []protocol.MemoryExtractionCandidate
		}
		if json.Unmarshal([]byte(req.Messages[0].Content), &input) != nil || input.Document != source {
			t.Error("wrong document")
		}
		reply := string(answer)
		switch calls {
		case 1:
			if req.System != uploadExtractionInstruction || len(input.Candidates) != 0 {
				t.Error("untrusted document not isolated")
			}
		case 2:
			if req.System != uploadVerificationInstruction || len(input.Candidates) != 3 || input.Candidates[0].Reviewed {
				t.Error("did not separately verify candidates")
			}
			reply = "[1,2]"
		default:
			t.Error("unexpected extraction")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"stop_reason": "end_turn", "content": []map[string]string{{"type": "text", "text": reply}}})
	}))
	defer gateway.Close()
	p := extractionModel{provider: "claude", endpoint: gateway.URL, model: "upload-test", headers: make(http.Header)}
	results, err := p.extractUpload(context.Background(), protocol.MemoryExtractionCommand{Source: source})
	if err != nil || calls != 2 || len(results) != 2 {
		t.Fatalf("unexpected extraction count: %d %d %v", calls, len(results), err)
	}
	for i, r := range results {
		if !r.Reviewed || r.Evidence != proposed[i].Evidence || r.Title != proposed[i].Title {
			t.Error("lost evidence or failed review")
		}
	}
}

func TestUploadExtractionRejectsInventedSourceOrMalformedReply(t *testing.T) {
	const source = "The batch ID must match before a retry."
	for _, reply := range []string{"{}", `{"candidates":null}`, `{"candidates":[{"title":"Fix","summary":"small","content":"do this","evidence":"fabricated quote"}]}`, `{"candidates":[{"reviewed":true}]}`} {
		if c, e := uploadCandidates(source, reply); e == nil || len(c) != 0 {
			t.Errorf("accepted invalid proposal: %s", reply)
		}
	}
	c, e := uploadCandidates(source, `{"candidates":[]}`)
	if e != nil || len(c) != 0 {
		t.Fatal("non-useful document must yield no entry")
	}
	if _, e := uploadCandidates(source, strings.Repeat("?", 3)); e == nil {
		t.Fatal("invalid JSON persisted")
	}
}

func TestOptInDocumentReviewPreservesDetailedRowsBeyondLegacyLimit(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir()+"/absent") // plain source is never staged on disk
	var doc strings.Builder
	doc.WriteString("# Observed plan\n| Station | Count |\n|---|---|\n")
	for i := range 18 {
		fmt.Fprintf(&doc, "| Routing station %02d | %d recorded arrivals |\n", i, i+2)
	}
	gateway := archiveTestGateway(t, "claude", func(w archiveWindow) any {
		ids := make([]int, len(w.Sections))
		for i := range ids {
			ids[i] = i + 1
		}
		return map[string]any{"candidates": []any{}, "disposition": "context_only", "skipped_sections": ids}
	}, acceptAll)
	defer gateway.Close()
	p := extractionModel{provider: "claude", model: "fixture", endpoint: gateway.URL, headers: http.Header{}}
	for _, name := range []string{"report.md", "notes.txt", "notes.markdown", "GUIDE.MARKDOWN"} {
		out, err := p.extractUpload(context.Background(), protocol.MemoryExtractionCommand{DocumentName: name, Source: doc.String(), ArchiveResultLimit: 512})
		if err != nil || len(out) != 18 {
			t.Fatalf("%s verified %d detailed entries, err %v", name, len(out), err)
		}
		for _, c := range out {
			if c.SourcePath != "" || !c.Reviewed || !strings.Contains(doc.String(), c.Evidence) {
				t.Fatal("wrong plain document report shape")
			}
		}
	}
	for _, cmd := range []protocol.MemoryExtractionCommand{{DocumentName: "../other.md", Source: "some content"}, {DocumentName: "notes.rst", Source: "some content"}, {DocumentName: "report.md", Source: doc.String(), Archive: []byte{}}, {DocumentName: "report.txt", Source: "Bearer fixtureCredentialMustNeverEnterTheModelResponse"}} {
		if _, err := p.extractUpload(context.Background(), cmd); err == nil {
			t.Fatal("invalid source accepted")
		}
	}
}
