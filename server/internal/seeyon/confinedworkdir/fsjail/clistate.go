package fsjail

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// CLIStatePaths lists config directories and files that coding CLIs use for
// login, API keys, and their own session state. A confined run still needs
// these, or the CLI reports that it is not logged in. They are not working
// directories: other projects under the home directory stay denied.
//
// Only paths that exist are returned. Missing tools add nothing.
func CLIStatePaths() (dirs, files []string) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil, nil
	}
	return existingCLIState(home)
}

func existingCLIState(home string) (dirs, files []string) {
	for _, path := range cliStateDirs(home) {
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		dirs = append(dirs, path)
	}
	for _, path := range cliStateFiles(home) {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		files = append(files, path)
	}
	return dirs, files
}

func cliStateDirs(home string) []string {
	configHome := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if configHome == "" {
		configHome = filepath.Join(home, ".config")
	}
	dirs := []string{
		filepath.Join(home, ".claude"),
		envOr(home, "CODEX_HOME", ".codex"),
		filepath.Join(home, ".cursor"),
		filepath.Join(home, ".codebuddy"),
		filepath.Join(configHome, "opencode"),
		filepath.Join(home, ".copilot"),
		filepath.Join(home, ".codeartsdoer"),
		filepath.Join(configHome, "deveco"),
		envOr(home, "OPENCLAW_STATE_DIR", ".openclaw"),
		filepath.Join(home, ".clawdbot"),
		filepath.Join(home, ".pi"),
		filepath.Join(home, ".omp"),
		envOr(home, "HERMES_HOME", ".hermes"),
		filepath.Join(home, ".kimi"),
		filepath.Join(home, ".kimi-code"),
		envOr(home, "REASONIX_HOME", ".reasonix"),
		envOr(home, "DSH_HOME", ".dsh"),
		filepath.Join(home, ".kiro"),
		filepath.Join(home, ".qoder"),
		filepath.Join(home, ".qoder-cn"),
		filepath.Join(home, ".traecli"),
		filepath.Join(home, ".gemini"),
		envOr(home, "GROK_HOME", ".grok"),
		envOr(home, "QWEN_HOME", ".qwen"),
		envOr(home, "QWENPAW_WORKING_DIR", ".qwenpaw"),
		filepath.Join(home, ".copaw"),
		filepath.Join(home, ".minimax"),
		filepath.Join(home, ".agents"),
	}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs,
			filepath.Join(home, "Library", "Application Support", "Cursor"),
			filepath.Join(home, "Library", "Application Support", "CodeBuddy"),
		)
	}
	return dirs
}

func cliStateFiles(home string) []string {
	return []string{
		filepath.Join(home, ".claude.json"),
		filepath.Join(home, ".codebuddy.json"),
	}
}

func envOr(home, envKey, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
		return v
	}
	return filepath.Join(home, fallback)
}
