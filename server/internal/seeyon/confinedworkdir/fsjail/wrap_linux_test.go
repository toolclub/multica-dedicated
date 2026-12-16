//go:build linux

package fsjail

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 2 && os.Args[1] == ApplyArg {
		if err := ApplyAndExec(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func TestLandlockAllowsFileWhitelistAndDeniesOutside(t *testing.T) {
	if err := Supported(); err != nil {
		t.Skip(err.Error())
	}
	base, err := os.MkdirTemp("/var", "multica-fsjail-")
	if err != nil {
		t.Skip(err.Error())
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "inside.txt"), []byte("inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const secretBody = "TOP-SECRET-PAYLOAD"
	secret := filepath.Join(base, "secret.txt")
	if err := os.WriteFile(secret, []byte(secretBody+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(base, "claude.json")
	if err := os.WriteFile(cfg, []byte("APIKEY-MARKER\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	inside := runLandlock(t, Spec{Root: root}, "/bin/cat", filepath.Join(root, "inside.txt"))
	if inside.err != nil || !strings.Contains(inside.out, "inside") {
		t.Fatalf("read inside jail: err=%v out=%q", inside.err, inside.out)
	}

	denied := runLandlock(t, Spec{Root: root}, "/bin/cat", secret)
	if denied.err == nil || strings.Contains(denied.out, secretBody) {
		t.Fatalf("read outside jail: err=%v out=%q", denied.err, denied.out)
	}

	allowed := runLandlock(t, Spec{Root: root, WritableFiles: []string{cfg}}, "/bin/cat", cfg)
	if allowed.err != nil || !strings.Contains(allowed.out, "APIKEY-MARKER") {
		t.Fatalf("credential file: err=%v out=%q", allowed.err, allowed.out)
	}
	if strings.Contains(allowed.out, "invalid argument") {
		t.Fatalf("landlock rejected the file rule: %q", allowed.out)
	}
	// The helper must set no_new_privs before restriction, and the policy
	// must survive exec plus another child process (without any capability).
	inherited := runLandlock(t, Spec{Root: root}, "/bin/sh", "-c", `grep '^NoNewPrivs:' /proc/self/status; /bin/cat "$1"; /bin/cat "$2"`, "sh", filepath.Join(root, "inside.txt"), secret)
	if inherited.err == nil || !strings.Contains(inherited.out, "inside") || strings.Contains(inherited.out, secretBody) || !strings.Contains(inherited.out, "NoNewPrivs:\t1") {
		t.Fatalf("child policy/no_new_privs: %v %q", inherited.err, inherited.out)
	}

}

type landlockResult struct {
	out string
	err error
}

func runLandlock(t *testing.T, spec Spec, argv ...string) landlockResult {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	if err := Wrap(cmd, spec); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	return landlockResult{out: string(out), err: err}
}
