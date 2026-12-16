//go:build darwin

package appsruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func init() {
	// Unit tests use fake native clients and must never access an OS account.
	if os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" {
		runClaudeKeychain = func(string, string) ([]byte, error) { return nil, os.ErrNotExist }
	}
}

func TestClaudeKeychainNamespaceIsAccountScopedAndNormalized(t *testing.T) {
	first := claudeKeychainService(filepath.Join(t.TempDir(), "account-a"))
	second := claudeKeychainService(filepath.Join(t.TempDir(), "account-b"))
	if first == second || first == "Claude Code-credentials" {
		t.Fatal("native keychain namespace was not isolated")
	}
	if claudeKeychainService("/tmp/caf\u00e9") != claudeKeychainService("/tmp/cafe\u0301") {
		t.Fatal("keychain service does not match native Unicode normalization")
	}
}

func TestClaudeKeychainReadDoesNotReuseFileAfterNativeStorageFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(filepath.Join(dir, "config", ".credentials.json"), []byte("stale-file")); err != nil {
		t.Fatal(err)
	}
	original := runClaudeKeychain
	t.Cleanup(func() { runClaudeKeychain = original })
	runClaudeKeychain = func(actual, action string) ([]byte, error) {
		if actual != dir || action != "find-generic-password" {
			t.Fatal("unexpected scoped keychain request")
		}
		return nil, errors.New("synthetic inaccessible keychain")
	}
	if _, err := readClaudeCredentialStore(dir); err == nil || err.Error() != "credential_recovery_required" {
		t.Fatal("read silently reused a stale credential file")
	}
	runClaudeKeychain = func(string, string) ([]byte, error) { return nil, os.ErrNotExist }
	if raw, err := readClaudeCredentialStore(dir); err != nil || string(raw) != "stale-file" {
		t.Fatal("missing keychain item did not use the scoped file")
	}
}

func TestClaudeCloseExportsBeforeDeletingScopedKeychainGrant(t *testing.T) {
	for _, deleteFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "delete failure"}[deleteFails], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestClaudeControlHelper$", "--", "--claude-native-control-helper")
			rpc, err := startClaudeControl(ctx, cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer rpc.Close()
			dir := t.TempDir()
			if err = os.MkdirAll(filepath.Join(dir, "config"), 0700); err != nil {
				t.Fatal(err)
			}
			raw := json.RawMessage(`{"claudeAiOauth":{"accessToken":"unrelated"},"mcpOAuth":{"figma|scope":{"serverName":"figma","serverUrl":"https://mcp.figma.com/mcp","accessToken":"fresh-scoped-grant"}}}`)
			original := runClaudeKeychain
			t.Cleanup(func() { runClaudeKeychain = original })
			deleted := false
			runClaudeKeychain = func(actual, action string) ([]byte, error) {
				if actual != dir {
					t.Fatal("accessed a different native scope")
				}
				select {
				case <-rpc.done:
				default:
					t.Fatal("keychain export started while native writer was alive")
				}
				if action == "find-generic-password" {
					if deleted {
						return nil, os.ErrNotExist
					}
					return raw, nil
				}
				if action != "delete-generic-password" {
					t.Fatal("unexpected keychain command")
				}
				stored, err := readPrivateFile(filepath.Join(dir, "config", ".credentials.json"))
				if err != nil || !strings.Contains(string(stored), "fresh-scoped-grant") || strings.Contains(string(stored), "unrelated") {
					t.Fatal("keychain entry deleted before filtered grant was saved")
				}
				if deleteFails {
					return nil, errors.New("synthetic delete failure")
				}
				deleted = true
				return nil, nil
			}
			client := &claudeAccountClient{dir: dir, app: adapters["figma"], rpc: rpc}
			client.Close()
			_, err = client.Credentials()
			if deleteFails {
				if err == nil || err.Error() != "credential_recovery_required" {
					t.Fatal("cleanup failure did not preserve recovery requirement")
				}
			} else if err != nil || !deleted {
				t.Fatal("scoped grant export failed")
			}
		})
	}
}
