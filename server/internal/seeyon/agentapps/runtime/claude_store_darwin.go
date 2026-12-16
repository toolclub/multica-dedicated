//go:build darwin

package appsruntime

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/processtree"
	"golang.org/x/text/unicode/norm"
)

// Security.framework resolves the user's keychain preferences through HOME.
// Claude's configuration and secure-storage namespace remain account-specific.
func claudeNativeHome(dir string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return filepath.Join(dir, "home")
}

func claudePlatformEnvironment() []string {
	account, err := claudeKeychainAccount()
	if err != nil {
		return nil
	}
	return []string{"USER=" + account}
}

func claudeKeychainService(dir string) string {
	digest := sha256.Sum256([]byte(norm.NFC.String(filepath.Join(dir, "config"))))
	return fmt.Sprintf("Claude Code-credentials-%x", digest[:4])
}

func claudeKeychainAccount() (string, error) {
	current, err := user.Current()
	if err != nil {
		return "", err
	}
	name := current.Username
	if name == "" || strings.ContainsAny(name, "\x00\r\n") {
		return "claude-code-user", nil
	}
	for _, char := range name {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '.' || char == '_' || char == '-') {
			return "claude-code-user", nil
		}
	}
	return name, nil
}

func scopedClaudeKeychain(dir, action string) ([]byte, error) {
	account, err := claudeKeychainAccount()
	if err != nil {
		return nil, errors.New("native_credentials_unavailable")
	}
	args := []string{action, "-s", claudeKeychainService(dir), "-a", account}
	if action == "find-generic-password" {
		args = append(args, "-w")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return processtree.Output(ctx, exec.CommandContext(ctx, "/usr/bin/security", args...), time.Second)
}

var runClaudeKeychain = scopedClaudeKeychain

func readClaudeCredentialStore(dir string) ([]byte, error) {
	raw, err := runClaudeKeychain(dir, "find-generic-password")
	if err == nil {
		return raw, nil
	}
	var exit *exec.ExitError
	if os.IsNotExist(err) || errors.As(err, &exit) && exit.ExitCode() == 44 {
		return readPrivateFile(filepath.Join(dir, "config", ".credentials.json"))
	}
	return nil, errors.New("credential_recovery_required")
}

// The writer has exited and its latest state has been saved before this call.
func removeClaudeCredentialStore(dir string) error {
	_, err := runClaudeKeychain(dir, "delete-generic-password")
	var exit *exec.ExitError
	if err == nil || os.IsNotExist(err) || errors.As(err, &exit) && exit.ExitCode() == 44 {
		return nil
	}
	return errors.New("credential_recovery_required")
}
