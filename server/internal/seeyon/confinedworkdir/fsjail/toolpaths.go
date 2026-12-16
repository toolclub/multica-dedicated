package fsjail

import (
	"os"
	"path/filepath"
	"strings"
)

// ToolPaths lists build-tool directories a confined agent may use. The list is
// fixed in the program: there is no per-agent setting for it. Only directories
// that exist on this machine are returned.
//
// readOnly directories hold toolchains (the agent may run them, not rewrite
// the install). writable directories hold build caches and local repositories.
// The home directory itself, ~/.ssh, ~/.cache, and ~/.local stay denied.
func ToolPaths() (readOnly, writable []string) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil, nil
	}
	return existingToolPaths(home)
}

func existingToolPaths(home string) (readOnly, writable []string) {
	for _, name := range []string{".sdkman", ".nvm", ".pyenv", ".asdf", ".cargo"} {
		if path := existingDir(filepath.Join(home, name)); path != "" {
			readOnly = append(readOnly, path)
		}
	}
	for _, name := range []string{".m2", ".gradle", ".npm"} {
		if path := existingDir(filepath.Join(home, name)); path != "" {
			writable = append(writable, path)
		}
	}
	return readOnly, writable
}

func existingDir(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return ""
	}
	return path
}
