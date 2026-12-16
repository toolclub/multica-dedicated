package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/pelletier/go-toml/v2"
)

func foregroundExtractionOrigin(task Task, provider string, entry AgentEntry, version, daemonID string, env *execenv.Environment) *protocol.MemoryExtractionOrigin {
	if !task.StartClaimSupported || task.SeeyonExtractionRoute == "" || task.Agent == nil || len(task.Agent.CustomArgs) > 0 || len(task.Agent.CustomEnv) > 0 || len(task.ConnectorCredentials) > 0 || daemonID == "" {
		return nil
	}
	// A provider-specific launch configuration can select another gateway or
	// remote agent independently of the daemon's memory model connection.
	if provider != "codex" && provider != "claude" && len(task.Agent.RuntimeConfig) != 0 {
		var config map[string]json.RawMessage
		if json.Unmarshal(task.Agent.RuntimeConfig, &config) != nil || len(config) != 0 {
			return nil
		}
	}
	if provider == "codex" && env.CodexHome == "" {
		return nil
	}
	p, ok := runtimeExtractionProvider(provider, entry, version, env.CodexHome)
	if !ok {
		return nil
	}
	// A resumed session can keep a different model from the user's current default.
	if task.PriorSessionID != "" && task.Agent.Model == "" && entry.Model == "" && (provider == "opencode" || provider == "kimi" && p.native != nil) {
		return nil
	}
	if p.catalog != nil {
		if _, found := p.catalog.selectModel(strings.TrimSpace(task.Agent.Model)); !found {
			return nil
		}
	} else if provider != "claude" && provider != "codex" {
		if _, err := p.extractionModelName(task.Agent.Model); err != nil {
			return nil
		}
	}
	route := p.route()
	if route != task.SeeyonExtractionRoute {
		return nil
	}
	if p.native != nil && provider == "kimi" {
		if !nativeKimiProjectConfigSafe(env.WorkDir) {
			return nil
		}
	} else if !extractionProjectConfigSafe(provider, env.WorkDir) {
		return nil
	}
	input := task.ThreadName // For a direct issue assignment this is the claimed issue title.
	if task.ChatSessionID != "" {
		input = task.ChatMessage
	} else if task.TriggerCommentID != "" {
		input = task.TriggerCommentContent
	}
	if strings.TrimSpace(input) == "" {
		return nil
	}
	return &protocol.MemoryExtractionOrigin{OwnerInputDigest: agentmemory.Digest(input), Route: route, DaemonID: daemonID, Provider: provider, ProjectID: task.ProjectID, Model: task.Agent.Model}
}

// Pi extensions can register a provider under an existing name. The standalone
// inference call cannot attest the connection chosen by arbitrary extension code.
func piExtensionDirectorySafe(home string) bool {
	if !filepath.IsAbs(home) {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(home, "extensions"))
	if err != nil {
		return os.IsNotExist(err)
	}
	for _, entry := range entries {
		// Pi discovers JS/TS files, linked extensions, and package directories.
		switch filepath.Ext(entry.Name()) {
		case ".js", ".ts", ".mjs", ".mts", ".cjs", ".cts":
			return false
		}
		if !entry.Type().IsRegular() {
			return false
		}
	}
	return true
}

func piExtensionSettingsSafe(settings []byte) bool {
	if len(settings) == 0 {
		return true
	}
	var config struct {
		Extensions []string
		Packages   []json.RawMessage
	}
	return json.Unmarshal(settings, &config) == nil && len(config.Extensions) == 0 && len(config.Packages) == 0
}

// Project-scoped gateway overrides cannot be reconstructed from the daemon's
// user-level extraction route. Permit ordinary tool and permission settings.
func extractionProjectConfigSafe(provider, workdir string) bool {
	if !filepath.IsAbs(workdir) {
		return false
	}
	var paths []string
	var global string
	switch provider {
	case "codex":
		paths = []string{".codex/config.toml"}
		global = filepath.Join(connectionHome("CODEX_HOME", ".codex"), "config.toml")
	case "opencode":
		// Skills and MCP declarations are common in managed workspaces. Only
		// configuration that could redirect the model invalidates the source.
		paths = []string{"opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc", ".opencode/plugin", ".opencode/plugins", ".env", ".env.local"}
	case "claude", "codebuddy", "pi":
		dir := "." + provider + "/"
		paths = []string{dir + "settings.json", dir + "settings.local.json"}
		if provider != "claude" {
			paths = append(paths, dir+"models.json")
		}
		global = filepath.Join(connectionHome(strings.ToUpper(provider)+"_CONFIG_DIR", "."+provider), "settings.json")
		if provider == "pi" {
			home := piExtractionHome()
			settings, ok := readConnectionSettings(home, "settings.json")
			if !ok || !piExtensionSettingsSafe(settings) || !piExtensionDirectorySafe(home) {
				return false
			}
			global = filepath.Join(home, "settings.json")
		}
	default:
		// The runtime owner pins the daemon-level compatible connection.
		// Decline project-local configuration that might redirect the CLI.
		paths = []string{"." + provider, provider + ".json", provider + ".jsonc", ".env", ".env.local"}
	}
	for d := filepath.Clean(workdir); ; d = filepath.Dir(d) {
		if provider == "pi" && !piExtensionDirectorySafe(filepath.Join(d, ".pi")) {
			return false
		}
		for _, name := range paths {
			p := filepath.Join(d, filepath.FromSlash(name))
			if p == global {
				continue
			}
			info, e := os.Lstat(p)
			if os.IsNotExist(e) {
				continue
			}
			if provider == "opencode" {
				if e != nil || !info.Mode().IsRegular() || !strings.HasPrefix(filepath.Base(p), "opencode.json") || !openCodeNeutralProjectConfig(p) {
					return false
				}
				continue
			}
			if global == "" || filepath.Base(name) == "models.json" {
				return false
			}
			if e != nil || !info.Mode().IsRegular() || info.Size() > 256<<10 {
				return false
			}
			data, ok := readConnectionSettings(filepath.Dir(p), filepath.Base(p))
			if !ok {
				return false
			}
			var fields map[string]any
			if provider == "pi" || provider == "codebuddy" {
				if json.Unmarshal(data, &fields) != nil {
					return false
				}
				if provider == "pi" {
					if !piExtensionSettingsSafe(data) {
						return false
					}
					delete(fields, "extensions")
					delete(fields, "packages")
				}
				// Cosmetic and presentation settings cannot change the model route.
				for key := range fields {
					switch key {
					case "theme", "quietStartup", "hideThinkingBlock", "showHardwareCursor", "language",
						"compaction", "branchSummary", "collapseChangelog", "showCacheMissNotices",
						"terminal", "images", "doubleEscapeAction", "treeFilterMode", "editorPaddingX",
						"outputPad", "autocompleteMaxVisible", "markdown", "warnings", "tuiMode", "fullscreenExitOutput":
					default:
						return false
					}
				}
				continue
			}
			if provider == "codex" {
				if toml.Unmarshal(data, &fields) != nil {
					return false
				}
				for _, k := range []string{"model", "model_provider", "model_providers", "openai_base_url", "profile", "profiles"} {
					if _, yes := fields[k]; yes {
						return false
					}
				}
			} else {
				if json.Unmarshal(data, &fields) != nil {
					return false
				}
				for _, k := range []string{"model", "apiKeyHelper", "awsAuthRefresh", "awsCredentialExport"} {
					if _, yes := fields[k]; yes {
						return false
					}
				}
				if env, yes := fields["env"]; yes {
					m, ok := env.(map[string]any)
					if !ok {
						return false
					}
					for k := range m {
						if strings.HasPrefix(k, "ANTHROPIC_") || strings.HasPrefix(k, "CLAUDE_CODE_USE_") || k == "CLAUDE_CODE_OAUTH_TOKEN" || k == "CLAUDE_CONFIG_DIR" {
							return false
						}
					}
				}
			}
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	return true
}
