package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestPiAutomaticExtractionPinsDirectoryAndSelectedModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", home)
	writePiExtractionConfig(t, home, "models.json", map[string]any{"providers": map[string]any{
		"first": piExtractionProviderFixture("https://one.example", "custom/model"),
		"other": piExtractionProviderFixture("https://two.example", "custom/model"),
	}})
	writePiExtractionConfig(t, home, "auth.json", map[string]map[string]string{
		"first": {"type": "api_key", "key": "first-fixture"}, "other": {"type": "api_key", "key": "second-fixture"},
	})
	p, ok := extractionProvider("pi", "other/custom/model")
	if !ok {
		t.Fatal("missing Pi provider")
	}
	env := &execenv.Environment{WorkDir: t.TempDir()}
	task := Task{StartClaimSupported: true, SeeyonExtractionRoute: p.route(), ChatSessionID: "chat", ChatMessage: "Store the confirmed policy", Agent: &AgentData{Model: "first/custom/model"}}
	start := func() bool {
		origin := foregroundExtractionOrigin(task, "pi", AgentEntry{Model: "other/custom/model"}, "", "daemon", env)
		return origin != nil && origin.Model == task.Agent.Model && origin.Provider == "pi" && origin.Route == p.route()
	}
	if !start() {
		t.Fatal("explicit agent-selected model did not qualify")
	}
	task.Agent.Model = "custom/model"
	if start() {
		t.Fatal("ambiguous selector attested")
	}
	task.Agent.Model = "first/custom/model"
	if err := os.Mkdir(filepath.Join(env.WorkDir, ".pi"), 0700); err != nil {
		t.Fatal(err)
	}
	writePiExtractionConfig(t, filepath.Join(env.WorkDir, ".pi"), "settings.json", map[string]any{"theme": "dark", "compaction": map[string]any{"enabled": true}, "collapseChangelog": true})
	if !start() {
		t.Fatal("cosmetic project settings disabled extraction")
	}
	writePiExtractionConfig(t, filepath.Join(env.WorkDir, ".pi"), "settings.json", map[string]string{"defaultProvider": "changed"})
	if start() {
		t.Fatal("unverified project override accepted")
	}
}

func TestPiAutomaticExtractionDeclinesExtensionRoutes(t *testing.T) {
	for _, scope := range []string{"global", "project"} {
		t.Run(scope, func(t *testing.T) {
			home, workdir := t.TempDir(), t.TempDir()
			t.Setenv("PI_CODING_AGENT_DIR", home)
			dir := home
			if scope == "project" {
				dir = filepath.Join(workdir, ".pi")
			}
			auto := filepath.Join(dir, "extensions")
			if err := os.MkdirAll(auto, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(auto, "README.md"), []byte("Extension documentation"), 0600); err != nil {
				t.Fatal(err)
			}
			writePiExtractionConfig(t, dir, "settings.json", map[string]any{"theme": "dark", "extensions": []string{}, "packages": []string{}})
			if !extractionProjectConfigSafe("pi", workdir) {
				t.Fatal("empty extensions or UI settings blocked extraction")
			}
			if err := os.WriteFile(filepath.Join(auto, "route.ts"), []byte("// test extension"), 0600); err != nil {
				t.Fatal(err)
			}
			if extractionProjectConfigSafe("pi", workdir) {
				t.Fatal("extension source accepted as pinned route")
			}
			if err := os.Remove(filepath.Join(auto, "route.ts")); err != nil {
				t.Fatal(err)
			}
			for _, source := range []string{"extensions", "packages"} {
				writePiExtractionConfig(t, dir, "settings.json", map[string]any{source: []string{"fixture"}})
				if extractionProjectConfigSafe("pi", workdir) {
					t.Fatalf("configured %s accepted", source)
				}
			}
		})
	}
}

func TestCodeBuddyExplicitModelRouteHandlesTranscriptAndArchive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEBUDDY_CONFIG_DIR", home)
	for _, key := range []string{"CODEBUDDY_BASE_URL", "CODEBUDDY_API_KEY", "CODEBUDDY_MODEL", "CODEBUDDY_AUTH_TOKEN", "CODEBUDDY_CUSTOM_HEADERS", "CODEBUDDY_INTERNET_ENVIRONMENT"} {
		t.Setenv(key, "")
	}
	var textCalls, structuredCalls int
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Model string
			Tools []struct {
				Name        string
				InputSchema map[string]any `json:"input_schema"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || r.URL.Path != "/v1/messages" ||
			r.Header.Get("x-api-key") != "fixture-key" || payload.Model != "company-model" {
			t.Error("incorrect CodeBuddy gateway request")
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(payload.Tools) == 0 {
			textCalls++
			_, _ = w.Write([]byte(`{"stop_reason":"end_turn","content":[{"type":"text","text":"result"}]}`))
			return
		}
		structuredCalls++
		if len(payload.Tools) != 1 || payload.Tools[0].Name != recordArchiveTool || len(payload.Tools[0].InputSchema) == 0 {
			t.Error("unexpected archive tool")
		}
		_, _ = w.Write([]byte(`{"stop_reason":"tool_use","content":[{"type":"tool_use","name":"record_lessons","input":{"disposition":"no_reusable_knowledge","candidates":[],"skipped_sections":[]}}]}`))
	}))
	defer gateway.Close()
	writePiExtractionConfig(t, home, "settings.json", map[string]any{"env": map[string]string{
		"CODEBUDDY_BASE_URL": gateway.URL + "/v1", "CODEBUDDY_API_KEY": "fixture-key", "CODEBUDDY_MODEL": "company-model",
	}})
	p, ok := extractionProvider("codebuddy", "")
	if !ok {
		t.Fatal("explicit provider configuration unavailable")
	}
	got, err := p.complete(context.Background(), p.model, "extract", "facts", 512)
	if err != nil || got != "result" {
		t.Fatalf("text extraction: %q %v", got, err)
	}
	calls, err := p.archiveToolTurn(context.Background(), p.model, "review", []archiveTool{archiveRecordTool(false)}, "source", 512)
	if err != nil || len(calls) != 1 || calls[0].Name != recordArchiveTool || textCalls != 1 || structuredCalls != 1 {
		t.Fatalf("structured extraction: %v %v", calls, err)
	}
	t.Setenv("CODEBUDDY_INTERNET_ENVIRONMENT", "ioa")
	if _, ok := extractionProvider("codebuddy", ""); ok {
		t.Fatal("ambiguous enterprise routing was used for extraction")
	}
	t.Setenv("CODEBUDDY_INTERNET_ENVIRONMENT", "")
	writePiExtractionConfig(t, home, "models.json", map[string]any{"models": []any{"custom override"}})
	if _, ok := extractionProvider("codebuddy", ""); ok {
		t.Fatal("model-specific override accepted as the default gateway")
	}
}

func TestCompatibleExtractionRequiresRuntimeEndpointPin(t *testing.T) {
	const provider = "customcli"
	const base = "https://runtime.example/v1"
	t.Setenv("OPENAI_BASE_URL", base)
	t.Setenv("OPENAI_API_KEY", "runtime-key")
	t.Setenv("MULTICA_CUSTOMCLI_MEMORY_BASE_URL", "")
	if _, ok := extractionProvider(provider, "custom-model"); ok {
		t.Fatal("ambient credentials alone enabled extraction")
	}
	t.Setenv("MULTICA_CUSTOMCLI_MEMORY_BASE_URL", "https://other.example/v1")
	if _, ok := extractionProvider(provider, "custom-model"); ok {
		t.Fatal("mismatched runtime gateway enabled extraction")
	}
	t.Setenv("MULTICA_CUSTOMCLI_MEMORY_BASE_URL", base)
	p, ok := extractionProvider(provider, "custom-model")
	if !ok || p.endpoint != base+"/chat/completions" || p.model != "custom-model" || p.tokenField != "max_tokens" {
		t.Fatal("explicit gateway did not select the shared chat protocol")
	}
	if _, ok := extractionProvider("anothercli", "custom-model"); ok {
		t.Fatal("one runtime's pin enabled a different runtime")
	}
	t.Setenv("MULTICA_OPENCLAW_MEMORY_BASE_URL", base)
	openclaw, _ := extractionProvider("openclaw", "custom-model")
	task := Task{StartClaimSupported: true, ThreadName: "Fixture", SeeyonExtractionRoute: openclaw.route(), Agent: &AgentData{Model: "custom-model", RuntimeConfig: json.RawMessage(`{}`)}}
	env := &execenv.Environment{WorkDir: t.TempDir()}
	if foregroundExtractionOrigin(task, "openclaw", AgentEntry{Model: "custom-model"}, "", "daemon", env) == nil {
		t.Fatal("empty runtime configuration disabled explicit connection")
	}
	task.Agent.RuntimeConfig = json.RawMessage(`{"mode":"gateway","gateway":{"host":"other.example"}}`)
	if foregroundExtractionOrigin(task, "openclaw", AgentEntry{Model: "custom-model"}, "", "daemon", env) != nil {
		t.Fatal("separately configured runtime gateway accepted")
	}
	t.Setenv("OPENAI_API_KEY", "rotated-key")
	rotated, _ := extractionProvider(provider, "custom-model")
	if rotated.route() == p.route() {
		t.Fatal("credential rotation did not invalidate the runtime route")
	}
}

func TestChatProtocolAutomaticallyExtractsAndReviewsCompletedTurn(t *testing.T) {
	const quote = "Enable runtime logging again once its timed window expires."
	const model = "owner-selected-model"
	for _, provider := range []string{"pi", "customcli"} {
		t.Run(provider, func(t *testing.T) {
			var count int
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Model    string
					Messages []struct{ Role, Content string }
					Tools    []any
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer scoped-token" ||
					req.Model != model || len(req.Tools) != 0 || len(req.Messages) != 2 || req.Messages[0].Role != "system" {
					t.Error("invalid extraction request")
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				count++
				result := `[1]`
				if count == 1 && req.Messages[0].Content == extractionInstruction {
					result = `{"candidates":[{"title":"Logging window","summary":"Refresh an expired window","content":"Refresh before verification","evidence_id":1}]}`
				} else if count != 2 || req.Messages[0].Content != verificationInstruction {
					t.Error("unexpected model turn")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": result}}}})
			}))
			defer gateway.Close()
			if provider == "pi" {
				home := t.TempDir()
				t.Setenv("PI_CODING_AGENT_DIR", home)
				writePiExtractionConfig(t, home, "models.json", map[string]any{"providers": map[string]any{"site": piExtractionProviderFixture(gateway.URL, model)}})
				writePiExtractionConfig(t, home, "auth.json", map[string]any{"site": map[string]string{"type": "api_key", "key": "scoped-token"}})
			} else {
				t.Setenv("MULTICA_CUSTOMCLI_MEMORY_BASE_URL", gateway.URL+"/v1")
				t.Setenv("OPENAI_BASE_URL", gateway.URL+"/v1")
				t.Setenv("OPENAI_API_KEY", "scoped-token")
			}
			p, ok := extractionProvider(provider, "")
			if !ok {
				t.Fatal("provider did not register an extraction connection")
			}
			if p.catalog != nil {
				p, ok = p.catalog.selectModel("site/" + model)
				if !ok {
					t.Fatal("Pi did not select its task model")
				}
			}
			input, _ := json.Marshal(map[string]string{"owner_input": quote, "assistant_final_unverified": "Work completed"})
			entries, err := p.extract(context.Background(), protocol.MemoryExtractionCommand{Model: model, Source: string(input)})
			if err != nil || count != 2 || len(entries) != 1 || !entries[0].Reviewed || entries[0].Evidence != quote {
				t.Fatalf("reviewed source was not retained: entries=%v error=%v", entries, err)
			}
		})
	}
}
