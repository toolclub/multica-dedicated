package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// OpenCode 2.x runs against a separate resident service and schema. Its local
// v1 files cannot attest that service's effective connection or model.
var openCodeV1 = regexp.MustCompile(`^(?:opencode\s+)?v?1\.[0-9]+\.[0-9]+(?:[-+][[:alnum:].-]+)?$`)

// OpenCode run accepts a catalog selector. The compatible gateway instead
// receives the SDK's api.id, including slashes inside the upstream model ID.
func openCodeExtractionModel(defaultModel string) (extractionModel, bool) {
	home := filepath.Join(connectionHome("XDG_CONFIG_HOME", ".config"), "opencode")
	catalog := &extractionCatalog{runtime: "opencode", routes: make(map[string]extractionModel)}
	result := extractionModel{provider: "opencode", catalog: catalog}
	var cfg struct {
		Model    string
		Plugin   []json.RawMessage
		Enabled  []string `json:"enabled_providers"`
		Disabled []string `json:"disabled_providers"`
		Provider map[string]struct {
			Whitelist, Blacklist []string
			NPM                  string
			Options              map[string]json.RawMessage
			Models               map[string]struct {
				Status                               string
				ID                                   string
				Options, Headers, Provider, Variants map[string]json.RawMessage
			}
		}
	}
	// These files merge in the native CLI. Accept one static config rather
	// than guessing at effective credentials across competing documents.
	var raw []byte
	for _, name := range []string{"config.json", "opencode.json", "opencode.jsonc"} {
		b, readable := readConnectionSettings(home, name)
		if !readable {
			return result, false
		}
		if len(b) == 0 {
			continue
		}
		if len(raw) != 0 {
			return result, false
		}
		raw, _ = stripJSONC(b)
		if len(raw) == 0 {
			return result, false
		}
	}
	if json.Unmarshal(raw, &cfg) != nil || len(cfg.Plugin) > 0 {
		return result, false
	}
	for _, dir := range []string{"plugin", "plugins"} {
		if _, e := os.Lstat(filepath.Join(home, dir)); !os.IsNotExist(e) {
			return result, false
		}
	}
	catalog.defaultSelector = defaultModel
	if catalog.defaultSelector == "" || catalog.defaultSelector == "default" {
		catalog.defaultSelector = cfg.Model
	}
	for name, p := range cfg.Provider {
		if p.NPM != "@ai-sdk/openai-compatible" || strings.Contains(name, "/") || slices.Contains(cfg.Disabled, name) || (cfg.Enabled != nil && !slices.Contains(cfg.Enabled, name)) {
			continue
		}
		var base, key string
		if len(p.Options) != 2 || json.Unmarshal(p.Options["baseURL"], &base) != nil || json.Unmarshal(p.Options["apiKey"], &key) != nil {
			continue
		}
		base = openCodeConnectionValue(base, "_BASE_URL")
		key = openCodeConnectionValue(key, "_API_KEY")
		endpoint, valid := extractionEndpoint(base, "chat/completions")
		if !valid || key == "" || strings.ContainsAny(key, "\r\n") {
			continue
		}
		if pin := os.Getenv("MULTICA_OPENCODE_MEMORY_BASE_URL"); pin != "" {
			pinned, ok := extractionEndpoint(pin, "chat/completions")
			if !ok || endpoint != pinned {
				continue
			}
		}
		connection := extractionModel{provider: "opencode", endpoint: endpoint, headers: make(http.Header), tokenField: "max_tokens"}
		connection.headers.Set("Authorization", "Bearer "+key)
		for id, m := range p.Models {
			if id == "" || slices.Contains(p.Blacklist, id) || p.Whitelist != nil && !slices.Contains(p.Whitelist, id) || m.Status == "deprecated" || m.Status == "alpha" || len(m.Options)+len(m.Provider)+len(m.Headers)+len(m.Variants) != 0 {
				continue
			}
			target := connection
			target.model = m.ID
			if target.model == "" {
				target.model = id
			}
			catalog.routes[name+"/"+id] = target
		}
	}
	return result, len(catalog.routes) > 0 && openCodeLocalRoute()
}

// OpenCode 1.x can fetch an organization's config after it reads user config.
// Inspect only whether the active account selects an org, never account rows,
// transcripts or login credentials. Missing tooling or ambiguous stores decline.
func openCodeLocalRoute() bool { return openCodeLocalAccount(false) }

func openCodeLocalAccount(native bool) bool {
	for _, k := range []string{"OPENCODE_CONFIG", "OPENCODE_CONFIG_CONTENT", "OPENCODE_CONFIG_DIR", "OPENCODE_AUTH_CONTENT", "OPENCODE_CONSOLE_TOKEN", "OPENCODE_TEST_MANAGED_CONFIG_DIR"} {
		if os.Getenv(k) != "" {
			return false
		}
	}
	managed := "/etc/opencode"
	paths := []string{}
	switch runtime.GOOS {
	case "darwin":
		managed = "/Library/Application Support/opencode"
		current, e := user.Current()
		if e != nil {
			return false
		}
		const prefs = "/Library/Managed Preferences"
		paths = append(paths, filepath.Join(prefs, "ai.opencode.managed.plist"), filepath.Join(prefs, current.Username, "ai.opencode.managed.plist"))
	case "windows":
		root := os.Getenv("ProgramData")
		if root == "" {
			root = `C:\ProgramData`
		}
		managed = filepath.Join(root, "opencode")
	}
	data := filepath.Join(connectionHome("XDG_DATA_HOME", ".local/share"), "opencode")
	paths = append(paths, filepath.Join(managed, "opencode.json"), filepath.Join(managed, "opencode.jsonc"))
	if !native {
		paths = append(paths, filepath.Join(data, "auth.json"))
	}
	for _, path := range paths {
		if _, e := os.Lstat(path); !os.IsNotExist(e) {
			return false
		}
	}
	db := os.Getenv("OPENCODE_DB")
	if db == ":memory:" {
		return true
	}
	if db == "" {
		matches, e := filepath.Glob(filepath.Join(data, "opencode*.db"))
		if e != nil || len(matches) > 1 {
			return false
		}
		if len(matches) == 0 {
			return true
		}
		db = matches[0]
	} else if !filepath.IsAbs(db) {
		db = filepath.Join(data, db)
	}
	if info, e := os.Stat(db); e != nil || !info.Mode().IsRegular() {
		return os.IsNotExist(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	sql := "PRAGMA trusted_schema=OFF; SELECT EXISTS(SELECT 1 FROM account_state WHERE id=1 AND active_account_id IS NOT NULL AND active_org_id IS NOT NULL)"
	cmd := exec.CommandContext(ctx, "sqlite3", "-batch", "-init", os.DevNull, "-readonly", db, sql)
	// The metadata reader does not need the model gateway environment.
	cmd.Env = []string{}
	out, e := cmd.Output()
	if native && errors.Is(e, exec.ErrNotFound) {
		// Minimal runtime images commonly ship Python's SQLite binding only.
		py := exec.CommandContext(ctx, "python3", "-I", "-c", "import pathlib,sqlite3,sys; db=sqlite3.connect(pathlib.Path(sys.argv[1]).as_uri()+'?mode=ro',uri=True); db.execute('PRAGMA trusted_schema=OFF'); print(db.execute(sys.argv[2]).fetchone()[0])", db, strings.TrimPrefix(sql, "PRAGMA trusted_schema=OFF; "))
		py.Env = []string{}
		out, e = py.Output()
	}
	return e == nil && bytes.Equal(bytes.TrimSpace(out), []byte("0"))
}

var openCodeEnvRef = regexp.MustCompile(`^\{env:([A-Z][A-Z0-9_]*)\}$`)

// Substitute only a native reference naming the matching kind of credential
// or endpoint. Never expand files, shell commands or task control tokens.
func openCodeConnectionValue(value, suffix string) string {
	if ref := openCodeEnvRef.FindStringSubmatch(value); ref != nil {
		if strings.HasSuffix(ref[1], suffix) && !strings.HasPrefix(ref[1], "MULTICA_") {
			return os.Getenv(ref[1])
		}
		return ""
	}
	if strings.ContainsAny(value, "{}$") || strings.HasPrefix(value, "!") {
		return ""
	}
	return value
}

func openCodeNeutralProjectConfig(path string) bool {
	data, ok := readConnectionSettings(filepath.Dir(path), filepath.Base(path))
	if !ok {
		return false
	}
	raw, e := stripJSONC(data)
	var fields map[string]json.RawMessage
	if e != nil || json.Unmarshal(raw, &fields) != nil {
		return false
	}
	for k := range fields {
		switch k {
		case "$schema", "mcp", "permission", "permissions", "instructions", "skills", "tui", "theme", "formatter", "lsp", "watcher":
		default:
			return false
		}
	}
	return true
}
