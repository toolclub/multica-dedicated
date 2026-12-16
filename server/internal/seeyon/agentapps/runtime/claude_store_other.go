//go:build !darwin

package appsruntime

import "path/filepath"

func claudePlatformEnvironment() []string { return nil }

func claudeNativeHome(dir string) string { return filepath.Join(dir, "home") }

func readClaudeCredentialStore(dir string) ([]byte, error) {
	return readPrivateFile(filepath.Join(dir, "config", ".credentials.json"))
}

func removeClaudeCredentialStore(string) error { return nil }
