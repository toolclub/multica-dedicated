// Per-task variable materialization. The server hands the daemon the
// invoker's decrypted personal variables in the claim response; this file
// turns them into the agent's runtime environment.
//
//   - The reserved GITLAB_TOKEN is materialized as a GIT_ASKPASS helper
//     script under the task temp dir, so the token never enters argv, the
//     agent environment, or logs (spec C-13).
//   - Every other variable becomes a plain environment variable, which is
//     what a general MCP/CLI credential needs (spec C-15).
//
// Helpers live under the task temp dir and are removed by the existing
// RemoveTaskTempDir cleanup at task end. by AI.Coding
package execenv

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CredentialHelperSet is the set of helper scripts plus the environment
// variables pointing at them. Always paired with a cleanup call.
type CredentialHelperSet struct {
	// Dir is the private directory holding the helper scripts.
	Dir string
	// Env entries to layer into the agent environment (e.g.
	// GIT_ASKPASS=/path/git-askpass.sh).
	Env map[string]string
	// Paths of all created helper scripts, for explicit removal.
	paths []string
}

// WriteCredentialHelpers materializes one askpass helper script per
// connector identity. Each script echoes the secret for the standard
// askpass contract (`$1` is the prompt). Returns nil when creds is empty.
func WriteCredentialHelpers(taskTempDir string, creds map[string]string) (*CredentialHelperSet, error) {
	if len(creds) == 0 {
		return nil, nil
	}
	dir := filepath.Join(taskTempDir, "creds")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("credential helper dir: %w", err)
	}
	set := &CredentialHelperSet{Dir: dir, Env: map[string]string{}}
	// Deterministic order for reproducible scripts and tests.
	names := make([]string, 0, len(creds))
	for name := range creds {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		secret := creds[name]
		if secret == "" {
			continue
		}
		// GitLab keeps the safe channel: an askpass script, never the env.
		if strings.EqualFold(name, gitlabTokenName) {
			script, err := writeAskpassScript(dir, name, secret)
			if err != nil {
				set.Cleanup()
				return nil, err
			}
			set.paths = append(set.paths, script)
			set.Env["GIT_ASKPASS"] = script
			continue
		}
		// Every other variable is a plain environment variable the agent
		// reads by name.
		set.Env[name] = secret
	}
	if len(set.Env) == 0 {
		set.Cleanup()
		return nil, nil
	}
	return set, nil
}

// gitlabTokenName mirrors variables.GitLabTokenName without importing the
// server package from the daemon client.
const gitlabTokenName = "GITLAB_TOKEN"

// writeAskpassScript writes one helper that answers any prompt with the
// secret. 0700 on the file; the parent dir is already 0700.
func writeAskpassScript(dir, identity, secret string) (string, error) {
	name := "askpass-" + sanitizeFilename(identity) + ".sh"
	path := filepath.Join(dir, name)
	// Single-quoted shell string with every single quote escaped the
	// '\''-style way keeps the secret from ever being interpreted.
	body := "#!/bin/sh\nprintf '%s\\n' '" + strings.ReplaceAll(secret, "'", "'\\''") + "'\n"
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		return "", fmt.Errorf("credential helper %s: %w", identity, err)
	}
	return path, nil
}

// sanitizeFilename keeps the identity recognizable but path-safe.
func sanitizeFilename(identity string) string {
	r := strings.NewReplacer("@", "-at-", "/", "_", "\\", "_", ":", "_", " ", "_")
	return r.Replace(identity)
}

// Cleanup removes the helper scripts. Safe to call multiple times; errors
// are returned but cleanup is best-effort during task teardown.
func (s *CredentialHelperSet) Cleanup() error {
	if s == nil {
		return nil
	}
	var firstErr error
	for _, p := range s.paths {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	s.paths = nil
	return firstErr
}
