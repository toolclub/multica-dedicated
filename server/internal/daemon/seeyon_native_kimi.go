package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/pelletier/go-toml/v2"
)

// Kimi Code's ACP and print commands both persist conversations. Keep each
// extraction turn in a fresh data root and project just the native model
// connection. The original home never gains an extraction session or prompt.
type kimiExtractionSettings struct {
	home             string
	config           map[string]any
	credentialHashes map[string]string
	childEnv         map[string]string
	localFiles       map[string][]byte
}

// Kimi Code's ACP launcher reads the provider catalog from KIMI_CODE_HOME.
// Its project agent files select instructions and tools; .kimi-code/local.toml
// supplies additional directories only. A Node preload can instead load
// project-relative JavaScript or dotenv before Kimi resolves its model route.
func nativeKimiProjectConfigSafe(workdir string) bool {
	if !filepath.IsAbs(workdir) || os.Getenv("BASH_ENV") != "" || os.Getenv("ENV") != "" {
		return false
	}
	for _, option := range strings.Fields(os.Getenv("NODE_OPTIONS")) {
		limit, ok := strings.CutPrefix(strings.ReplaceAll(option, "_", "-"), "--max-old-space-size=")
		if !ok {
			return false
		}
		if _, err := strconv.ParseUint(limit, 10, 32); err != nil {
			return false
		}
	}
	return true
}

func loadNativeKimiSettings() (*kimiExtractionSettings, bool) {
	home := connectionHome("KIMI_CODE_HOME", ".kimi-code")
	raw, ok := readConnectionSettings(home, "config.toml")
	var original map[string]any
	if !ok || len(raw) > 0 && toml.Unmarshal(raw, &original) != nil {
		return nil, false
	}
	p := &kimiExtractionSettings{home: home, config: map[string]any{}, credentialHashes: map[string]string{}, localFiles: map[string][]byte{}, childEnv: map[string]string{}}
	for _, kv := range nativeExtractionEnv() {
		k, v, _ := strings.Cut(kv, "=")
		p.childEnv[k] = v
	}
	for _, key := range []string{"default_model", "default_provider", "providers", "models", "model_overrides", "thinking"} {
		if v, exists := original[key]; exists {
			p.config[key] = v
		}
	}
	providers, _ := p.config["providers"].(map[string]any)
	if len(providers) == 0 && (p.childEnv["KIMI_MODEL_NAME"] == "" || p.childEnv["KIMI_MODEL_API_KEY"] == "") {
		return nil, false
	}
	for _, v := range providers {
		provider, _ := v.(map[string]any)
		if ref, ok := provider["oauth"].(map[string]any); ok {
			key, _ := ref["key"].(string)
			key = strings.TrimPrefix(key, "oauth/")
			if key == "" || strings.HasPrefix(key, ".") || strings.ContainsAny(key, `/\`) {
				return nil, false
			}
			body, ok := readConnectionSettings(filepath.Join(home, "credentials"), key+".json")
			var token struct {
				Access  string `json:"access_token"`
				Refresh string `json:"refresh_token"`
			}
			if !ok || len(body) == 0 || json.Unmarshal(body, &token) != nil || token.Access == "" {
				return nil, false
			}
			// Refreshes that only replace the short-lived access token retain
			// the same native account route. Opaque refresh-token rotation is
			// conservatively treated as a new destination.
			binding := token.Refresh
			if binding == "" {
				binding = token.Access
			}
			digest := sha256.Sum256([]byte(binding))
			p.credentialHashes[key] = hex.EncodeToString(digest[:])
			// Pin the access token that was verified. Never give a disposable
			// process a refresh token it could rotate away from the foreground.
			var fields map[string]json.RawMessage
			if json.Unmarshal(body, &fields) != nil {
				return nil, false
			}
			delete(fields, "refresh_token")
			p.localFiles[filepath.Join("credentials", key+".json")], _ = json.Marshal(fields)
		}
	}
	for _, name := range []string{"region", "device_id"} {
		b, ok := readConnectionSettings(home, name)
		if !ok {
			return nil, false
		}
		if len(b) > 0 {
			p.localFiles[name] = b
		}
	}
	return p, true
}

func nativeKimiIdentity() (string, bool) {
	p, ok := loadNativeKimiSettings()
	if !ok {
		return "", false
	}
	return p.identity(), true
}

func (p *kimiExtractionSettings) identity() string {
	credentialEnv := map[string]bool{}
	providers, _ := p.config["providers"].(map[string]any)
	for _, value := range providers {
		provider, _ := value.(map[string]any)
		if k, ok := provider["api_key_env"].(string); ok {
			credentialEnv[k] = true
		}
	}
	env := map[string]string{}
	for k, v := range p.childEnv {
		if credentialEnv[k] || strings.HasPrefix(k, "KIMI_") || strings.HasPrefix(k, "OPENAI_") || strings.HasPrefix(k, "ANTHROPIC_") || strings.HasPrefix(k, "GOOGLE_") {
			env[k] = v
		}
	}
	// api_key_env may name any operator-chosen variable. Capture its value
	// together with native model overrides, independent of terminal state.
	data, _ := json.Marshal([]any{"kimi-native-acp", p.home, p.config, p.credentialHashes, p.localFiles["region"], p.localFiles["device_id"], env})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (p *kimiExtractionSettings) prepare(root string) (map[string]string, string, error) {
	home := filepath.Join(root, "home")
	work := filepath.Join(root, "work")
	data := filepath.Join(home, ".kimi-code")
	for _, path := range []string{filepath.Join(data, "agents"), filepath.Join(data, "credentials"), filepath.Join(work, ".git")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, "", err
		}
	}
	for name, b := range p.localFiles {
		if err := os.WriteFile(filepath.Join(data, name), b, 0600); err != nil {
			return nil, "", err
		}
	}
	// An empty global allowlist enables every tool in Kimi. The intersection
	// of this allowlist and denylist is empty even before the profile loads.
	p.config["tools"] = map[string]any{"enabled": []string{"Read"}, "disabled": []string{"Read"}}
	p.config["telemetry"] = false
	p.config["auto_session_title"] = false
	p.config["builtin_product_skills"] = false
	cfg, err := toml.Marshal(p.config)
	if err != nil {
		return nil, "", err
	}
	if err = os.WriteFile(filepath.Join(data, "config.toml"), cfg, 0600); err != nil {
		return nil, "", err
	}
	const profile = "---\nname: agent\noverride: true\ndescription: Review supplied evidence\ntools: []\nsubagents: []\n---\nExtract or verify experience from the supplied data. Return only the requested JSON."
	if err = os.WriteFile(filepath.Join(data, "agents", "agent.md"), []byte(profile), 0600); err != nil {
		return nil, "", err
	}
	// The ordinary ACP backend merges overrides into the parent environment.
	// Clear inherited values first, then use the extraction environment.
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		env[k] = ""
	}
	for k, v := range p.childEnv {
		env[k] = v
	}
	env["HOME"] = home
	env["USERPROFILE"] = home
	env["KIMI_CODE_HOME"] = data
	env["KIMI_DISABLE_TELEMETRY"] = "1"
	env["KIMI_CODE_BUILTIN_PRODUCT_SKILLS"] = "0"
	return env, work, nil
}

func runNativeKimiPinned(ctx context.Context, binary, model, prompt, dir, expectedIdentity string) (string, error) {
	p, ok := loadNativeKimiSettings()
	if !ok || p.identity() != expectedIdentity {
		return "", errExtractionModel
	}
	root, err := os.MkdirTemp(dir, "kimi-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(root)
	env, work, err := p.prepare(root)
	if err != nil {
		return "", err
	}
	backend, err := agent.ResolveBackend("kimi", agent.Config{ExecutablePath: binary, Env: env, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		return "", err
	}
	if model == "default" {
		model = ""
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	session, err := backend.Execute(run, prompt, agent.ExecOptions{Cwd: work, Model: model, KimiNoTools: true})
	if err != nil {
		return "", errExtractionModel
	}
	for msg := range session.Messages {
		if msg.Type == agent.MessageToolUse || msg.Type == agent.MessageToolResult {
			cancel()
		}
	}
	result, ok := <-session.Result
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if !ok || run.Err() != nil {
		return "", errExtractionModel
	}
	if result.Status != "completed" {
		return "", nativeExtractionFailure(result.Error)
	}
	if strings.TrimSpace(result.Output) == "" || len(result.Output) > 1<<20 {
		return "", errExtractionModel
	}
	return result.Output, nil
}
