package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestNativeExtractionPreservesRegisteredAPIRoute(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "ANTHROPIC_CUSTOM_HEADERS", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_AUTH_TOKEN"} {
		t.Setenv(k, "")
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://gateway.example")
	t.Setenv("ANTHROPIC_API_KEY", "fixture-key")
	t.Setenv("ANTHROPIC_MODEL", "fixture-model")
	entry := AgentEntry{Path: filepath.Join(home, "test-claude")}
	direct, ok := extractionProvider("claude", "")
	if !ok {
		t.Fatal("fixture API not configured")
	}
	bound, ok := runtimeExtractionProvider("claude", entry, "2.1.312 (Claude Code)", "")
	if !ok || bound.native != nil || bound.route() != direct.route() {
		t.Fatal("working API route changed on upgrade")
	}
	t.Setenv("ANTHROPIC_BASE_URL", "")
	bound, ok = runtimeExtractionProvider("claude", entry, "2.1.312 (Claude Code)", "")
	if !ok || bound.native == nil {
		t.Fatal("no native fallback for CLI default endpoint")
	}
	t.Setenv("ANTHROPIC_API_KEY", "other-account")
	if _, err := bound.nativeJSON(context.Background(), "default", "review", "private"); err == nil {
		t.Fatal("stale account executed")
	}
}

func TestNativeExtractionRequiresCompleteGroundedResult(t *testing.T) {
	source := "Charge 87 cents for the second pallet only."
	input, _ := json.Marshal(map[string]string{"owner_input": source, "assistant_final_unverified": "Reviewed."})
	var dirs []string
	n := &nativeExtractor{identity: "account", identityNow: func() (string, bool) { return "account", true }}
	n.run = func(ctx context.Context, binary, model, prompt, dir, id string) (string, error) {
		dirs = append(dirs, dir)
		if id != "account" || model != "chosen-model" || !strings.Contains(prompt, source) {
			t.Fatal("scope missing")
		}
		if len(dirs) == 1 {
			return "```json\n" + `{"candidates":[{"title":"Pallet fee","summary":"Second pallet","content":"Charge 87 cents for the second pallet only.","evidence_id":1}]}` + "\n```", nil
		}
		return "[1]", nil
	}
	p := extractionModel{native: n, model: "default"}
	result, err := p.extract(context.Background(), protocol.MemoryExtractionCommand{Model: "chosen-model", Source: string(input)})
	if err != nil || len(result) != 1 || result[0].Evidence != source || !result[0].Reviewed || len(dirs) != 2 || dirs[0] == dirs[1] {
		t.Fatalf("failed source verification: %v %v", result, err)
	}
	for _, dir := range dirs {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("retained private turn")
		}
	}
	for _, bad := range []string{"", "progress only", "null", "{}", `{"disposition":"findings"}`, "[1] trailing"} {
		n.run = func(context.Context, string, string, string, string, string) (string, error) { return bad, nil }
		if _, err := p.nativeArchiveTurn(context.Background(), "chosen-model", "extract", "{}", []archiveTool{archiveRecordTool(false)}); err == nil {
			t.Errorf("accepted invalid archive reply %q", bad)
		}
	}
}

func TestNativeOpenCodeQuotaFrameDefersJob(t *testing.T) {
	_, err := nativeOpenCodeAnswer([]byte(`{"type":"error","error":{"name":"APIError","data":{"statusCode":429,"message":"rate limit exceeded"}}}`))
	var failure *extractionProviderFailure
	if !errors.As(err, &failure) || !failure.quotaLimited() {
		t.Fatalf("quota misclassified: %v", err)
	}
}
