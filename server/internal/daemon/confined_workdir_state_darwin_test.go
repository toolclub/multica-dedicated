//go:build darwin

package daemon

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/confinedworkdir/fsjail"
)

func TestConfinedProviderStateGrantIsAgentScoped(t *testing.T) {
	// The package TestMain redirects HOME into the OS temp tree, where the
	// Seatbelt profile allows writes by default. This test needs a home under a
	// tree the profile denies (/Users), so resolve the account's real home from
	// the user database rather than the environment.
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	home := account.HomeDir
	base, err := os.MkdirTemp(home, "multica-state-jail-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	root, envRoot := filepath.Join(base, "work"), filepath.Join(base, "env")
	for _, dir := range []string{root, envRoot} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, provider := range []string{"dsh-sessions", "reasonix-state"} {
		t.Run(provider, func(t *testing.T) {
			state := filepath.Join(base, "profile", provider, "runtime", "agent")
			sibling := filepath.Join(base, "profile", provider, "runtime", "other-agent")
			for _, dir := range []string{state, sibling} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			spec := (&taskConfinement{Root: root}).spec(envRoot, "", "/bin/sh", state)
			run := func(path string) error {
				cmd := exec.Command("/bin/sh", "-c", `printf SESSION_OK > "$1"`, "sh", path)
				if err := fsjail.Wrap(cmd, *spec); err != nil {
					t.Fatal(err)
				}
				return cmd.Run()
			}
			target := filepath.Join(state, "session.json")
			if err := run(target); err != nil {
				t.Fatalf("own session directory denied: %v", err)
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != "SESSION_OK" {
				t.Fatalf("session not written: %q %v", data, err)
			}
			if err := run(filepath.Join(sibling, "session.json")); err == nil {
				t.Fatal("other agent state was writable")
			}
		})
	}
}
