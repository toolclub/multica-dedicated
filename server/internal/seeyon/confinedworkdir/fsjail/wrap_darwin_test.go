//go:build darwin

package fsjail

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWrapDeniesPathsOutsideRoot(t *testing.T) {
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		t.Skip("sandbox-exec is not available")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(home, "multica-fsjail-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	outside, err := os.MkdirTemp(home, "multica-fsjail-secret-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(outside) })
	if err := os.WriteFile(filepath.Join(root, "inside.txt"), []byte("inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const secretBody = "TOP-SECRET-PAYLOAD"
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte(secretBody+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "leak")); err != nil {
		t.Fatal(err)
	}

	inside := runJailed(t, root, "/bin/cat", filepath.Join(root, "inside.txt"))
	if inside.err != nil {
		t.Fatalf("read inside jail: %v\n%s", inside.err, inside.out)
	}
	if !strings.Contains(inside.out, "inside") {
		t.Fatalf("inside output = %q", inside.out)
	}

	secret := runJailed(t, root, "/bin/cat", filepath.Join(outside, "secret.txt"))
	if secret.err == nil || strings.Contains(secret.out, secretBody) {
		t.Fatalf("read outside jail: err=%v out=%q", secret.err, secret.out)
	}

	leak := runJailed(t, root, "/bin/cat", filepath.Join(root, "leak"))
	if leak.err == nil || strings.Contains(leak.out, secretBody) {
		t.Fatalf("symlink escape: err=%v out=%q", leak.err, leak.out)
	}

	// Node resolves executable paths by checking each ancestor with lstat.
	for parent := filepath.Dir(root); parent != "/"; parent = filepath.Dir(parent) {
		metadata := runJailed(t, root, "/usr/bin/stat", "-f", "%HT", parent)
		if metadata.err != nil {
			t.Fatalf("stat allowed path ancestor %s: %v\n%s", parent, metadata.err, metadata.out)
		}
	}

	users := runJailed(t, root, "/bin/ls", "/Users")
	if users.err == nil {
		t.Fatalf("ls /Users succeeded:\n%s", users.out)
	}
}

func TestWrapAllowsCLIConfigFileButNotSiblingDirectory(t *testing.T) {
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		t.Skip("sandbox-exec is not available")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(home, "multica-fsjail-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	outside, err := os.MkdirTemp(home, "multica-fsjail-secret-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(outside) })
	cfg, err := os.CreateTemp(home, "multica-fsjail-cfg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(cfg.Name()) })
	if _, err := cfg.WriteString("APIKEY-MARKER\n"); err != nil {
		t.Fatal(err)
	}
	cfg.Close()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("TOP-SECRET-PAYLOAD\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("/bin/cat", cfg.Name())
	if err := Wrap(cmd, Spec{Root: root, WritableFiles: []string{cfg.Name()}}); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "APIKEY-MARKER") {
		t.Fatalf("config file: err=%v out=%q", err, string(out))
	}

	secret := runJailed(t, root, "/bin/cat", filepath.Join(outside, "secret.txt"))
	if secret.err == nil || strings.Contains(secret.out, "TOP-SECRET-PAYLOAD") {
		t.Fatalf("sibling still readable: err=%v out=%q", secret.err, secret.out)
	}
}

func TestWrapWithoutRootDoesNotConfine(t *testing.T) {
	cmd := exec.Command("/bin/echo", "ok")
	if err := Wrap(cmd, Spec{}); err != nil {
		t.Fatal(err)
	}
	if cmd.Path != "/bin/echo" {
		t.Fatalf("unconfigured wrap changed the command to %q", cmd.Path)
	}
}

type jailedResult struct {
	out string
	err error
}

func runJailed(t *testing.T, root, bin string, args ...string) jailedResult {
	t.Helper()
	cmd := exec.Command(bin, args...)
	if err := Wrap(cmd, Spec{Root: root}); err != nil {
		t.Fatalf("wrap: %v", err)
	}
	out, err := cmd.CombinedOutput()
	return jailedResult{out: string(out), err: err}
}

func TestWrapAllowsSymlinkedCLIState(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp(home, "multica-fsjail-links-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	root := filepath.Join(base, "root")
	real := filepath.Join(base, "real-state")
	alias := filepath.Join(base, "state-link")
	for _, dir := range []string{root, real} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(real, "config")
	if err := os.WriteFile(config, []byte("STATE_OK"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	fileAlias := filepath.Join(base, "config-link")
	if err := os.Symlink(config, fileAlias); err != nil {
		t.Fatal(err)
	}
	for name, spec := range map[string]Spec{
		"writable directory":  {Root: root, Writable: []string{alias}},
		"read-only directory": {Root: root, ReadOnly: []string{alias}},
		"credential file":     {Root: root, WritableFiles: []string{fileAlias}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(alias, "config")
			if name == "credential file" {
				path = fileAlias
			}
			cmd := exec.Command("/bin/cat", path)
			if err := Wrap(cmd, spec); err != nil {
				t.Fatal(err)
			}
			out, err := cmd.CombinedOutput()
			if err != nil || string(out) != "STATE_OK" {
				t.Fatalf("symlinked CLI state: %v, %s", err, out)
			}
			denied := exec.Command("/bin/cat", filepath.Join(base, "unrelated"))
			if err := os.WriteFile(filepath.Join(base, "unrelated"), []byte("DENIED"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := Wrap(denied, spec); err != nil {
				t.Fatal(err)
			}
			if out, err := denied.CombinedOutput(); err == nil || strings.Contains(string(out), "DENIED") {
				t.Fatalf("symlink grant exposed sibling: %v %s", err, out)
			}
			if name == "read-only directory" {
				write := exec.Command("/bin/sh", "-c", `printf BAD > "$1"`, "sh", config)
				if err := Wrap(write, spec); err != nil {
					t.Fatal(err)
				}
				if err := write.Run(); err == nil {
					t.Fatal("read-only target became writable")
				}
			}

		})
	}
}

func TestWrapRejectsSymlinkGrantToWholeHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	alias := filepath.Join(base, "config")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/true")
	if err := Wrap(cmd, Spec{Root: base, Writable: []string{alias}}); err == nil {
		t.Fatal("symlink widened grant to entire home")
	}
}
