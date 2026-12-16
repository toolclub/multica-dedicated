package confinedworkdir

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/confinedworkdir/fsjail"
)

func TestResolveUnset(t *testing.T) {
	got, err := Resolve("", "", "", false)
	if err != nil || got != "" {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestResolveKeepsSubdirectoryAndRejectsOutside(t *testing.T) {
	if err := fsjail.Supported(); err != nil {
		t.Skip(err.Error())
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "app")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	got, err := Resolve(root, child, child, false)
	if err != nil {
		t.Fatal(err)
	}
	if got == "" {
		t.Fatal("empty root")
	}
	if _, err := Resolve(root, outside, outside, false); err == nil {
		t.Fatal("directory outside the jail was accepted")
	}
	if _, err := Resolve(root, child, child, true); err == nil {
		t.Fatal("worktree was accepted")
	}
}
