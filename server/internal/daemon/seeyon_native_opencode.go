package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// OpenCode's run command persists its prompt in SQLite even in JSON mode.
// Use a private data directory. Project just the model connection from the
// owner's config; skills, MCP servers, agents and permission grants stay out.
func nativeOpenCodeSettings() (map[string]any, []byte, []byte, bool) {
	if !openCodeLocalAccount(true) || os.Getenv("MULTICA_OPENCODE_MEMORY_BASE_URL") != "" {
		return nil, nil, nil, false
	}
	config := map[string]any{"permission": "deny", "share": "disabled", "snapshot": false}
	home := filepath.Join(connectionHome("XDG_CONFIG_HOME", ".config"), "opencode")
	for _, name := range []string{"config.json", "opencode.json", "opencode.jsonc"} {
		raw, ok := readConnectionSettings(home, name)
		if !ok {
			return nil, nil, nil, false
		}
		if len(raw) == 0 {
			continue
		}
		data, err := stripJSONC(raw)
		var src map[string]json.RawMessage
		if err != nil || json.Unmarshal(data, &src) != nil || src == nil {
			return nil, nil, nil, false
		}
		// An agent or plugin may change the model or supply an auth provider.
		for _, key := range []string{"agent", "mode", "default_agent", "plugin", "plugins"} {
			if v := src[key]; len(v) > 0 && string(v) != "[]" && string(v) != "{}" {
				return nil, nil, nil, false
			}
		}
		for _, key := range []string{"provider", "enabled_providers", "disabled_providers", "model", "small_model"} {
			if val, found := src[key]; found {
				if _, exists := config[key]; exists || bytes.Contains(val, []byte("{file:")) {
					return nil, nil, nil, false
				}
				config[key] = val
			}
		}
	}
	for _, name := range []string{"plugin", "plugins", "agent", "agents"} {
		if _, err := os.Stat(filepath.Join(home, name)); !errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil, false
		}
	}
	auth, ok := readConnectionSettings(filepath.Join(connectionHome("XDG_DATA_HOME", ".local/share"), "opencode"), "auth.json")
	var accounts map[string]struct{ Type string }
	if !ok || len(auth) > 0 && json.Unmarshal(auth, &accounts) != nil {
		return nil, nil, nil, false
	}
	// A wellknown account downloads configuration from its own remote service,
	// which can override the isolated tool policy.
	for _, account := range accounts {
		if account.Type != "api" && account.Type != "oauth" {
			return nil, nil, nil, false
		}
	}
	recent, ok := readConnectionSettings(filepath.Join(connectionHome("XDG_STATE_HOME", ".local/state"), "opencode"), "model.json")
	return config, auth, recent, ok
}

// OpenCode picks a default using the user catalog and recent model list. An
// empty XDG cache would instead use the binary's bundled catalog. Keep one
// immutable local snapshot and digest so repeated section reviews don't scan
// megabytes of catalog metadata on every model turn.
var openCodeCatalogCache struct {
	sync.Mutex
	file   os.FileInfo
	data   []byte
	digest string
}

func openCodeCatalog() ([]byte, string, bool) {
	path := os.Getenv("OPENCODE_MODELS_PATH")
	if path == "" {
		if u := os.Getenv("OPENCODE_MODELS_URL"); u != "" && u != "https://models.opencode.ai" {
			return nil, "", false
		}
		path = filepath.Join(connectionHome("XDG_CACHE_HOME", ".cache"), "opencode", "models.json")
	}
	if !filepath.IsAbs(path) {
		return nil, "", false
	}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, "bundled", true
	}
	const maxCatalog = 24 << 20
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCatalog {
		return nil, "", false
	}
	c := &openCodeCatalogCache
	c.Lock()
	defer c.Unlock()
	if c.file != nil && os.SameFile(info, c.file) && info.Size() == c.file.Size() && info.ModTime() == c.file.ModTime() {
		return c.data, c.digest, true
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, "", false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, "", false
	}
	b, err := io.ReadAll(io.LimitReader(f, maxCatalog+1))
	if err != nil || len(b) > maxCatalog || !json.Valid(b) {
		return nil, "", false
	}
	digest := sha256.Sum256(b)
	c.file, c.data, c.digest = info, b, hex.EncodeToString(digest[:])
	return c.data, c.digest, true
}

func nativeOpenCodeIdentity() (string, bool) {
	cfg, auth, recent, ok := nativeOpenCodeSettings()
	if !ok {
		return "", false
	}
	_, catalog, ok := openCodeCatalog()
	if !ok {
		return "", false
	}
	return openCodeSnapshotDigest(cfg, auth, recent, catalog, nativeExtractionEnv()), true
}

func openCodeSnapshotDigest(cfg map[string]any, auth, recent []byte, catalog string, env []string) string {
	env = slices.Clone(env)
	slices.Sort(env)
	data, _ := json.Marshal([]any{"opencode-native-v1", cfg, auth, recent, catalog, env})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Cloud SDKs can choose an account from a profile, metadata service or token
// file after launch. A fingerprint of OpenCode's own auth store cannot pin it.
func openCodeExternalAccount(selector string, cfg map[string]any) bool {
	if selector == "" || selector == "default" {
		selector = ""
		if raw, ok := cfg["model"].(json.RawMessage); ok {
			_ = json.Unmarshal(raw, &selector)
		}
	}
	id, _, _ := strings.Cut(selector, "/")
	var providers map[string]struct{ NPM string }
	if raw, ok := cfg["provider"].(json.RawMessage); ok && json.Unmarshal(raw, &providers) != nil {
		return true
	}
	cloud := func(s string) bool {
		return strings.HasPrefix(s, "google-vertex") || strings.HasPrefix(s, "amazon-bedrock") || strings.HasPrefix(s, "azure-cognitive-services")
	}
	for name, provider := range providers {
		if (id == "" || id == name) && (cloud(name) || cloud(strings.TrimPrefix(provider.NPM, "@ai-sdk/"))) {
			return true
		}
	}
	if id != "" {
		return cloud(id)
	}
	for _, key := range []string{"AWS_PROFILE", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_VERTEX_PROJECT", "GOOGLE_CLOUD_PROJECT", "GCP_PROJECT", "GCLOUD_PROJECT", "AZURE_FEDERATED_TOKEN_FILE"} {
		if os.Getenv(key) != "" {
			return true
		}
	}
	return false
}

func runNativeOpenCodePinned(ctx context.Context, binary, model, prompt, dir, expected string) (string, error) {
	cfg, auth, recent, ok := nativeOpenCodeSettings()
	env := nativeExtractionEnv()
	catalog, catalogID, catalogOK := openCodeCatalog()
	if !ok || !catalogOK || openCodeSnapshotDigest(cfg, auth, recent, catalogID, env) != expected || openCodeExternalAccount(model, cfg) {
		return "", errExtractionModel
	}
	// Each extraction call gets its own directory, including concurrent ZIP
	// section reviews. The caller's workdir never receives credentials.
	root, err := os.MkdirTemp(dir, "opencode-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(root)
	for _, sub := range []string{"data", "state", "config", "cache"} {
		path := filepath.Join(root, sub)
		if err = os.MkdirAll(filepath.Join(path, "opencode"), 0700); err != nil {
			return "", err
		}
		env = append(env, "XDG_"+strings.ToUpper(sub)+"_HOME="+path)
	}
	if len(catalog) > 0 {
		path := filepath.Join(root, "cache", "opencode", "models.json")
		if err = os.WriteFile(path, catalog, 0600); err != nil {
			return "", err
		}
		env = append(env, "OPENCODE_MODELS_PATH="+path)
	}
	env = append(env, "OPENCODE_DISABLE_MODELS_FETCH=true", "HOME="+root, "USERPROFILE="+root)
	if len(auth) > 0 {
		// Pass the native auth store in the CLI's own environment. No session
		// database or transcript from a different run is available here.
		env = append(env, "OPENCODE_AUTH_CONTENT="+string(auth))
	}
	if len(recent) > 0 {
		if err = os.WriteFile(filepath.Join(root, "state", "opencode", "model.json"), recent, 0600); err != nil {
			return "", err
		}
	}
	body, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	env = append(env, "OPENCODE_CONFIG_CONTENT="+string(body), "OPENCODE_DB=:memory:", "OPENCODE_DISABLE_PROJECT_CONFIG=true", "OPENCODE_DISABLE_EXTERNAL_SKILLS=true", "OPENCODE_DISABLE_CLAUDE_CODE=true", "OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_SHARE=true", "OPENCODE_PERMISSION={\"*\":\"deny\"}")
	args := []string{"run", "--pure", "--format", "json", "--title", "Multica extraction"}
	if model != "" && model != "default" {
		args = append(args, "--model", model)
	}
	body, err = nativeExtractionCommand(ctx, binary, args, root, prompt, env)
	if err != nil {
		return "", err
	}
	return nativeOpenCodeAnswer(body)
}

func nativeOpenCodeAnswer(raw []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var answer strings.Builder
	ok := false
	for {
		var item struct {
			Type  string
			Error json.RawMessage
			Part  struct{ Text, Reason string }
		}
		err := dec.Decode(&item)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || ok {
			return "", errExtractionModel
		}
		switch item.Type {
		case "text":
			answer.WriteString(item.Part.Text)
		case "step_finish":
			if item.Part.Reason != "stop" {
				return "", errExtractionModel
			}
			ok = true
		case "error":
			return "", nativeExtractionFailure(string(item.Error))
		case "step_start", "reasoning":
		default:
			return "", errExtractionModel
		}
	}
	if !ok || strings.TrimSpace(answer.String()) == "" {
		return "", errExtractionModel
	}
	return answer.String(), nil
}
