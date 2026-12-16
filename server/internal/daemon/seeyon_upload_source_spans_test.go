package daemon

import (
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestSourceSpansRetryOnlyMissingExcerptAndCopyOriginalEvidence(t *testing.T) {
	const menu = "| 模块 | 二级菜单 |\n| --- | --- |\n| 会议管理 | 会议看板、会议室 |"
	const environment = "切换到目标环境后，在应用管理页查看应用编码。"
	const text = "# 标准应用\n\n" + menu + "\n\n# 迁移\n\n" + environment
	sections, _ := archiveSections(text, archiveOutline{})
	window := archiveWindow{Path: "复盘/原始记录.md", Text: text, Sections: sections}
	var batches [][]int
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Input string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var spans []uploadSourceSpan
		if err := json.Unmarshal([]byte(req.Input), &spans); err != nil {
			t.Error(err)
			return
		}
		ids := []int{}
		for _, span := range spans {
			ids = append(ids, span.ID)
		}
		batches = append(batches, ids)
		args := `{"excerpts":[{"id":1,"cards":[{"title":"会议菜单","body":"会议管理包含会议看板、会议室。"}]}]}`
		if len(spans) == 1 {
			args = `{"excerpts":[{"id":2,"cards":[{"title":"跨环境取值","body":"切到目标环境后，在应用管理页查询应用编码。"}]}]}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{
			map[string]string{"type": "function_call", "name": sourceSpansTool, "arguments": args},
		}})
	}))
	defer gateway.Close()
	p := extractionModel{provider: "codex", endpoint: gateway.URL}
	cards, pending, err := p.reviewSourceSpans(context.Background(), "model", window)
	if err != nil || len(cards) != 2 || len(pending) != 0 || !slices.Equal(batches[0], []int{1, 2}) || !slices.Equal(batches[1], []int{2}) || len(batches) != 2 {
		t.Fatalf("source retry was not scoped: %v, cards=%d pending=%v err=%v", batches, len(cards), pending, err)
	}
	for i, quote := range []string{menu, environment} {
		if cards[i].Evidence != quote || cards[i].SourcePath != window.Path || cards[i].Reviewed || cards[i].Summary != cards[i].Title {
			t.Fatalf("invalid runtime-copied evidence in card %d", i)
		}
	}
}

func TestSourceSpanRangeUnionPreservesUnreviewedGaps(t *testing.T) {
	ranges := []protocol.MemoryArchiveRange{{Start: 30, End: 32}, {Start: 1, End: 5}, {Start: 4, End: 6}, {Start: 1, End: 5}}
	want := []protocol.MemoryArchiveRange{{Start: 1, End: 6}, {Start: 30, End: 32}}
	if got := mergeSourceSpanRanges(ranges); !slices.Equal(got, want) {
		t.Fatalf("unexpected retries: %v", got)
	}
}

func TestSourceCatalogRetainsPreciseChildrenWithoutInventingNames(t *testing.T) {
	const source = "# 标准应用菜单树\n\n数据结构：应用 → 1级菜单 → 2级菜单 → 页面地址。\n"
	sections, _ := archiveSections(source, archiveOutline{})
	window := archiveWindow{Path: "原文.md", Text: source, Sections: sections}
	cards := keepSourceCatalog(window, archiveOutline{}, nil, true, true)
	const original = "数据结构：应用 → 1级菜单 → 2级菜单 → 页面地址。"
	if len(cards) != 1 || cards[0].Title != "标准应用菜单树｜数据结构" || cards[0].Evidence != original || !strings.Contains(cards[0].Content, original) || cards[0].Reviewed {
		t.Fatalf("catalog details were not copied for independent verification: %#v", cards)
	}
	if got := keepSourceCatalog(window, archiveOutline{}, cards, true, true); len(got) != 1 {
		t.Fatalf("copied an already retained catalog row: %d", len(got))
	}
}

func TestSourceSpansIsolateMixedPrivateLinesWithoutDroppingCleanNeighbors(t *testing.T) {
	const table = "| 环境 | 菜单路径 |\n| --- | --- |\n| 测试环境 | 系统管理 -> 应用维护 |"
	const dirty = "运维目录在 /home/example/multica-ldap-deploy，联系 person@example.invalid 处理。"
	const rule = "发版前必须先确认构建号与健康检查 commit 一致，再放行灰度。"
	text := "# 运维与环境说明\n\n" + table + "\n" + dirty + "\n" + rule + "\n"
	sections, _ := archiveSections(text, archiveOutline{})
	window := archiveWindow{Path: "ops.md", Text: text, Sections: sections}
	spans := sourceSpans(window)
	if len(spans) != 2 {
		t.Fatalf("expected 2 clean spans around dirty line, got %d: %#v", len(spans), spans)
	}
	if spans[0].Text != table || spans[1].Text != rule {
		t.Fatalf("unexpected span grouping: %#v", spans)
	}
	for i, s := range spans {
		if text[s.start:s.end] != s.Text {
			t.Fatalf("span %d offset mismatch: %q vs %q", i, text[s.start:s.end], s.Text)
		}
		if privateArchiveCandidate(protocol.MemoryExtractionCandidate{
			Title: "清理规则", Summary: "清理规则", Content: "保留干净事实", Evidence: s.Text, SourcePath: window.Path,
		}) {
			t.Fatalf("emitted span %d rejected by privateArchiveCandidate", i)
		}
	}
}

func TestSourceSpansAndVerifierAbortOnHardProviderFailures(t *testing.T) {
	var text strings.Builder
	text.WriteString("# 多章节规范\n\n")
	for i := range 6 {
		fmt.Fprintf(&text, "## 第 %d 节\n第 %d 条验收必须核对响应状态与校验摘要是否完全匹配。\n\n", i+1, i+1)
	}
	sections, _ := archiveSections(text.String(), archiveOutline{})
	window := archiveWindow{Path: "rules.md", Text: text.String(), Sections: sections}

	var calls atomic.Int32
	authFailure := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer authFailure.Close()

	p := extractionModel{provider: "codex", endpoint: authFailure.URL}
	_, _, err := p.reviewSourceSpans(context.Background(), "model", window)
	var failure *extractionProviderFailure
	if !errors.As(err, &failure) || failure.Status != http.StatusUnauthorized || calls.Load() != 1 {
		t.Fatalf("expected immediate abort on 401 without span retry storm, calls=%d err=%v", calls.Load(), err)
	}

	// Verify reviewArchiveWithSpans also aborts on hard HTTP 401 rather than deferring batches.
	calls.Store(0)
	const quote = "第 1 条验收必须核对响应状态与校验摘要是否完全匹配。"
	z, openErr := uploadarchive.Open(reviewArchiveZIP(t, map[string]string{"rules.md": text.String()}))
	if openErr != nil {
		t.Fatal(openErr)
	}
	pending := map[string][]protocol.MemoryArchiveRange{}
	_, err = p.reviewArchiveWithSpans(
		context.Background(),
		"model",
		z,
		[]protocol.MemoryExtractionCandidate{{Title: "第1条", Summary: "第1条", Content: quote, Evidence: quote, SourcePath: "rules.md"}},
		nil,
		10,
		map[string]string{"rules.md\x00" + quote: "多章节规范"},
		true,
		true,
		pending,
	)
	if !errors.As(err, &failure) || failure.Status != http.StatusUnauthorized || calls.Load() != 1 || len(pending) != 0 {
		t.Fatalf("verifier should abort on 401 without deferring to pending, calls=%d pending=%v err=%v", calls.Load(), pending, err)
	}
}

// A rate-limited verifier batch must keep batches already verified in the same
// round, stop immediately without sending subsequent batches, and defer all
// remaining batches into the partial receipt.
func TestVerifierRateLimitKeepsVerifiedBatchesAndDefersRemainingBatches(t *testing.T) {
	var text strings.Builder
	text.WriteString("# Acceptance rules\n\n")
	var candidates []protocol.MemoryExtractionCandidate
	scopes := map[string]string{}
	for i := 1; i <= 25; i++ {
		quote := fmt.Sprintf("Rule-%02d: every release must match build number %02d before rollout.", i, i)
		fmt.Fprintf(&text, "%s\n\n", quote)
		candidates = append(candidates, protocol.MemoryExtractionCandidate{Title: fmt.Sprintf("Rule %d", i), Summary: "release", Content: quote, Evidence: quote, SourcePath: "rules.md"})
		scopes["rules.md\x00"+quote] = "Acceptance rules"
	}
	z, err := uploadarchive.Open(reviewArchiveZIP(t, map[string]string{"rules.md": text.String()}))
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 2 {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		var body struct{ Input string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		var docs []archiveCitation
		_ = json.Unmarshal([]byte(body.Input), &docs)
		accepted := make([]int, 0, len(docs))
		for _, d := range docs {
			accepted = append(accepted, d.Index)
		}
		args, _ := json.Marshal(map[string]any{"accepted_indices": accepted})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []map[string]any{{"type": "function_call", "name": verifyArchiveTool, "arguments": string(args)}}})
	}))
	defer gateway.Close()
	p := extractionModel{provider: "codex", endpoint: gateway.URL}
	pending := map[string][]protocol.MemoryArchiveRange{}
	verified, err := p.reviewArchiveWithSpans(context.Background(), "model", z, candidates, nil, 100, scopes, true, true, pending)
	if err != nil || len(verified) != 12 {
		t.Fatalf("verified batch was discarded on 429: verified=%d err=%v", len(verified), err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected verifier batch 3 not to be sent after batch 2 hit 429, calls=%d", calls.Load())
	}
	if len(pending["rules.md"]) != 13 {
		t.Fatalf("expected all 13 remaining items from batches 2 and 3 to be deferred, got %d: %v", len(pending["rules.md"]), pending)
	}
}

// When the extraction gateway returns 429 with Retry-After: 120 on batch 2 of 3,
// reviewSourceSpans must keep batch 1's cards, defer both batch 2 and batch 3,
// and never fire per-span retries or batch 3 immediately.
func TestSourceSpansDefersRateLimitedAndRemainingBatchesWithoutImmediateRetry(t *testing.T) {
	var text strings.Builder
	text.WriteString("# Release Policy\n\n")
	for i := 1; i <= 18; i++ {
		fmt.Fprintf(&text, "## Section %02d\nRule-%02d: verify deployment checksum %02d before enabling traffic.\n\n", i, i, i)
	}
	sections, _ := archiveSections(text.String(), archiveOutline{})
	window := archiveWindow{Path: "policy.md", Text: text.String(), Sections: sections}

	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 2 {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		var body struct{ Input string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		var spans []uploadSourceSpan
		_ = json.Unmarshal([]byte(body.Input), &spans)
		type card struct{ Title, Body string }
		type block struct {
			ID    int    `json:"id"`
			Cards []card `json:"cards"`
		}
		excerpts := make([]block, 0, len(spans))
		for _, s := range spans {
			excerpts = append(excerpts, block{ID: s.ID, Cards: []card{{Title: fmt.Sprintf("Card %d", s.ID), Body: s.Text}}})
		}
		args, _ := json.Marshal(map[string]any{"excerpts": excerpts})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []map[string]any{{"type": "function_call", "name": sourceSpansTool, "arguments": string(args)}}})
	}))
	defer gateway.Close()

	p := extractionModel{provider: "codex", endpoint: gateway.URL}
	cards, unfinished, err := p.reviewSourceSpans(context.Background(), "model", window)
	if err != nil {
		t.Fatalf("expected rate-limited batch to defer cleanly, got err=%v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected batch 3 to be skipped after batch 2 got 429 (exactly 2 calls), got %d", calls.Load())
	}
	if len(cards) != 6 || len(unfinished) != 12 {
		t.Fatalf("expected 6 kept cards from batch 1 and 12 deferred spans from batches 2+3, got cards=%d unfinished=%d", len(cards), len(unfinished))
	}
}

func TestExtractMemoryDuplicateQuoteAcrossSectionsAndRetryAfterReceipt(t *testing.T) {
	isolatedExtractionConfig(t)
	const sharedQuote = "审批单超过 5000 元时必须由财务负责人二次复核。"

	var doc strings.Builder
	doc.WriteString("# 春季活动\n" + sharedQuote + "\n\n")
	for i := 2; i <= 6; i++ {
		fmt.Fprintf(&doc, "# 准备事项 %d\n春季批次辅助说明第 %d 节用于凑齐首批发包范围。\n\n", i, i)
	}
	autumnOffset := doc.Len()
	doc.WriteString("# 秋季活动\n" + sharedQuote + "\n\n")
	for i := 8; i <= 18; i++ {
		fmt.Fprintf(&doc, "# 后续章节 %d\n后续批次说明第 %d 节在限流后不应立即发起第三批请求。\n\n", i, i)
	}
	archiveBytes := reviewArchiveZIP(t, map[string]string{"campaigns.md": doc.String()})

	var round atomic.Int32
	round.Store(1)
	var extractCallsRound1 atomic.Int32
	var seenVerifyHeadings []string

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input string `json:"input"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		toolName := ""
		if len(req.Tools) > 0 {
			toolName = req.Tools[0].Name
		}
		if toolName == sourceSpansTool {
			if round.Load() == 1 {
				n := extractCallsRound1.Add(1)
				if n == 2 {
					w.Header().Set("Retry-After", "120")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
			}
			var spans []uploadSourceSpan
			if err := json.Unmarshal([]byte(req.Input), &spans); err != nil {
				t.Error(err)
				return
			}
			type card struct{ Title, Body string }
			type block struct {
				ID    int    `json:"id"`
				Cards []card `json:"cards"`
			}
			excerpts := make([]block, 0, len(spans))
			for _, s := range spans {
				var cards []card
				switch s.Heading {
				case "春季活动":
					cards = []card{{Title: "春季活动审批规则", Body: "春季活动：" + s.Text}}
				case "秋季活动":
					cards = []card{{Title: "秋季活动审批规则", Body: "秋季活动：" + s.Text}}
				default:
					cards = []card{}
				}
				excerpts = append(excerpts, block{ID: s.ID, Cards: cards})
			}
			args, _ := json.Marshal(map[string]any{"excerpts": excerpts})
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []map[string]any{{"type": "function_call", "name": sourceSpansTool, "arguments": string(args)}}})
			return
		}
		var docs []archiveCitation
		if err := json.Unmarshal([]byte(req.Input), &docs); err != nil {
			t.Error(err)
			return
		}
		accepted := make([]int, 0, len(docs))
		for _, d := range docs {
			seenVerifyHeadings = append(seenVerifyHeadings, d.Heading)
			accepted = append(accepted, d.Index)
		}
		args, _ := json.Marshal(map[string]any{"accepted_indices": accepted})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []map[string]any{{"type": "function_call", "name": verifyArchiveTool, "arguments": string(args)}}})
	}))
	defer gateway.Close()

	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), fmt.Appendf(nil, "model = \"gpt-5\"\nopenai_base_url = %q\n", gateway.URL), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), []byte(`{"OPENAI_API_KEY":"sk-test-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	provider, ok := extractionProvider("codex", "")
	if !ok {
		t.Fatal("codex provider fixture unavailable")
	}

	jobID := uuid.NewString()
	var currentCmd protocol.MemoryExtractionCommand
	reports := make(chan protocol.MemoryExtractionReport, 1)
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/claim") {
			_ = json.NewEncoder(w).Encode(currentCmd)
			return
		}
		var reported protocol.MemoryExtractionReport
		if err := json.NewDecoder(r.Body).Decode(&reported); err != nil {
			t.Error(err)
		}
		reports <- reported
		w.WriteHeader(http.StatusOK)
	}))
	defer control.Close()

	d := &Daemon{client: NewClient(control.URL)}

	// Round 1: Batch 1 (# 春季活动) succeeds, Batch 2 (# 秋季活动 + 5 spans) hits 429 Retry-After: 120, Batch 3 must not fire.
	currentCmd = protocol.MemoryExtractionCommand{
		ID: jobID, ClaimToken: "claim-round-1", Route: provider.route(), Model: "gpt-5", QuotaBackoff: true,
		Archive: archiveBytes, SourceSpans: true, DetailedReview: true,
		ArchiveResultLimit: 500, ArchiveReviewSeconds: 600,
		ExpiresAt: time.Now().Add(10 * time.Minute).UnixMilli(),
	}
	d.extractMemory(context.Background(), Runtime{ID: "rt-1", Provider: "codex"}, jobID, true)
	report1 := <-reports
	if extractCallsRound1.Load() != 2 {
		t.Fatalf("expected batch 3 not to fire after batch 2 received 429, extract calls=%d", extractCallsRound1.Load())
	}
	if report1.ErrorCode != "" || !report1.QuotaDeferred || report1.RetryAfterSeconds != 120 {
		t.Fatalf("expected partial receipt with retry_after_seconds=120, got error=%q retry_after=%d", report1.ErrorCode, report1.RetryAfterSeconds)
	}
	if len(report1.Candidates) != 1 || report1.Candidates[0].Title != "春季活动审批规则" || report1.Candidates[0].Evidence != sharedQuote || !report1.Candidates[0].Reviewed {
		t.Fatalf("expected Spring duplicate quote card to survive runtime verification, got %+v", report1.Candidates)
	}
	if len(seenVerifyHeadings) != 1 || seenVerifyHeadings[0] != "春季活动" {
		t.Fatalf("expected verifier to receive Spring section heading, got %v", seenVerifyHeadings)
	}
	pendingSpans := report1.ArchiveCoverage.Pending["campaigns.md"]
	if len(pendingSpans) == 0 || pendingSpans[0].Start < int64(autumnOffset) {
		t.Fatalf("expected pending ranges starting from Autumn section (%d), got %v", autumnOffset, pendingSpans)
	}

	// Round 2: Resume pending ranges (# 秋季活动 + Batch 3) — Autumn duplicate quote must also verify cleanly.
	round.Store(2)
	seenVerifyHeadings = nil
	currentCmd = protocol.MemoryExtractionCommand{
		ID: jobID, ClaimToken: "claim-round-2", Route: provider.route(), Model: "gpt-5",
		Archive:      archiveBytes,
		ArchiveDelta: &protocol.MemoryArchiveDelta{Paths: []string{"campaigns.md"}, Ranges: report1.ArchiveCoverage.Pending},
		SourceSpans:  true, DetailedReview: true,
		ArchiveResultLimit: 500, ArchiveReviewSeconds: 600,
		ExpiresAt: time.Now().Add(10 * time.Minute).UnixMilli(),
	}
	d.extractMemory(context.Background(), Runtime{ID: "rt-1", Provider: "codex"}, jobID, true)
	report2 := <-reports
	if report2.ErrorCode != "" || report2.RetryAfterSeconds != 0 || report2.ArchiveCoverage == nil || len(report2.ArchiveCoverage.Pending) != 0 {
		t.Fatalf("expected clean completion on resumed round 2, got %+v", report2)
	}
	if len(report2.Candidates) != 1 || report2.Candidates[0].Title != "秋季活动审批规则" || report2.Candidates[0].Evidence != sharedQuote || !report2.Candidates[0].Reviewed {
		t.Fatalf("expected Autumn duplicate quote card in round 2 receipt, got %+v", report2.Candidates)
	}
	if len(seenVerifyHeadings) != 1 || seenVerifyHeadings[0] != "秋季活动" {
		t.Fatalf("expected verifier to receive Autumn section heading in round 2, got %v", seenVerifyHeadings)
	}
}

// When two sections in the same file share an identical sentence and both
// succeed in the same round alongside an independent rule, runtime verification
// must locate each card by its extracted span rather than dropping both
// activity cards as whole-file ambiguous quotes.
func TestExtractMemorySameRoundDuplicateQuoteAcrossActivitiesKeepsBothCards(t *testing.T) {
	isolatedExtractionConfig(t)
	const sharedQuote = "审批单超过 5000 元时必须由财务负责人二次复核。"
	const independentQuote = "上线前必须完成灰度流量演练并登记回滚责任人。"

	doc := "# 春季活动\n" + sharedQuote + "\n\n# 秋季活动\n" + sharedQuote + "\n\n# 通用发布规范\n" + independentQuote + "\n"
	archiveBytes := reviewArchiveZIP(t, map[string]string{"campaigns.md": doc})

	var verifyHeadings []string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input string `json:"input"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if len(req.Tools) > 0 && req.Tools[0].Name == sourceSpansTool {
			var spans []uploadSourceSpan
			if err := json.Unmarshal([]byte(req.Input), &spans); err != nil {
				t.Error(err)
				return
			}
			type card struct{ Title, Body string }
			type block struct {
				ID    int    `json:"id"`
				Cards []card `json:"cards"`
			}
			excerpts := make([]block, 0, len(spans))
			for _, s := range spans {
				var cards []card
				switch s.Heading {
				case "春季活动":
					cards = []card{{Title: "春季活动审批规则", Body: "春季活动：" + s.Text}}
				case "秋季活动":
					cards = []card{{Title: "秋季活动审批规则", Body: "秋季活动：" + s.Text}}
				case "通用发布规范":
					cards = []card{{Title: "通用发布规范", Body: s.Text}}
				}
				excerpts = append(excerpts, block{ID: s.ID, Cards: cards})
			}
			args, _ := json.Marshal(map[string]any{"excerpts": excerpts})
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []map[string]any{{"type": "function_call", "name": sourceSpansTool, "arguments": string(args)}}})
			return
		}
		var docs []archiveCitation
		if err := json.Unmarshal([]byte(req.Input), &docs); err != nil {
			t.Error(err)
			return
		}
		accepted := make([]int, 0, len(docs))
		for _, d := range docs {
			verifyHeadings = append(verifyHeadings, d.Heading)
			accepted = append(accepted, d.Index)
		}
		args, _ := json.Marshal(map[string]any{"accepted_indices": accepted})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []map[string]any{{"type": "function_call", "name": verifyArchiveTool, "arguments": string(args)}}})
	}))
	defer gateway.Close()

	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), fmt.Appendf(nil, "model = \"gpt-5\"\nopenai_base_url = %q\n", gateway.URL), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), []byte(`{"OPENAI_API_KEY":"sk-test-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	provider, ok := extractionProvider("codex", "")
	if !ok {
		t.Fatal("codex provider fixture unavailable")
	}

	jobID := uuid.NewString()
	cmd := protocol.MemoryExtractionCommand{
		ID: jobID, ClaimToken: "claim-same-round", Route: provider.route(), Model: "gpt-5",
		Archive: archiveBytes, SourceSpans: true, DetailedReview: true,
		ArchiveResultLimit: 500, ArchiveReviewSeconds: 600,
		ExpiresAt: time.Now().Add(10 * time.Minute).UnixMilli(),
	}
	reports := make(chan protocol.MemoryExtractionReport, 1)
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/claim") {
			_ = json.NewEncoder(w).Encode(cmd)
			return
		}
		var reported protocol.MemoryExtractionReport
		if err := json.NewDecoder(r.Body).Decode(&reported); err != nil {
			t.Error(err)
		}
		reports <- reported
		w.WriteHeader(http.StatusOK)
	}))
	defer control.Close()

	d := &Daemon{client: NewClient(control.URL)}
	d.extractMemory(context.Background(), Runtime{ID: "rt-1", Provider: "codex"}, jobID, true)
	report := <-reports
	if report.ErrorCode != "" || report.ArchiveCoverage == nil || !report.ArchiveCoverage.Detailed || !slices.Equal(report.ArchiveCoverage.Reviewed, []string{"campaigns.md"}) {
		t.Fatalf("unexpected coverage report: %+v", report)
	}
	if !slices.Equal(verifyHeadings, []string{"春季活动", "秋季活动", "通用发布规范"}) {
		t.Fatalf("expected verifier to receive all 3 section headings in order, got %v", verifyHeadings)
	}
	if len(report.Candidates) != 3 {
		t.Fatalf("expected all 3 cards (both duplicate-quote activity rules + independent rule), got %d: %+v", len(report.Candidates), report.Candidates)
	}
	for i, wantTitle := range []string{"春季活动审批规则", "秋季活动审批规则", "通用发布规范"} {
		c := report.Candidates[i]
		if c.Title != wantTitle || !c.Reviewed || c.SourceRange == nil || doc[c.SourceRange.Start:c.SourceRange.End] != c.Evidence {
			t.Fatalf("candidate %d mismatch: %+v", i, c)
		}
	}
}
