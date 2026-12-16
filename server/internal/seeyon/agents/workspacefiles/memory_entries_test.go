package workspacefiles

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestReadOwnerAuthoredWorkspaceMemory(t *testing.T) {
	root, cmd := fixture(t, "Keep existing guidance.")
	cmd.Action = "import_memory"
	cmd.Path = protocol.WorkspaceMemoryEntriesPath
	ctx := context.Background()
	empty, err := ReadMemoryEntries(ctx, cmd, allow)
	if err != nil || len(empty.Documents) != 0 {
		t.Fatalf("empty directory: %+v %v", empty, err)
	}
	dir := filepath.Join(root, ".memory", "entries")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for file, body := range map[string]string{"entry.md": "# Workspace lesson", "ignore.txt": "Not markdown", "large.md": strings.Repeat("a", agentmemory.MaxContentBytes+1), "bad\nname.md": "invalid name"} {
		if err = os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Link(filepath.Join(root, "AGENTS.md"), filepath.Join(dir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(root, "AGENTS.md"), filepath.Join(dir, "symlink.md")); err != nil {
		t.Fatal(err)
	}
	got, err := ReadMemoryEntries(ctx, cmd, allow)
	if err != nil || len(got.Documents) != 1 || got.Documents[0].Content != "# Workspace lesson" || got.Skipped != 4 {
		t.Fatalf("read: %+v %v", got, err)
	}
	if err = os.Rename(dir, dir+"-other"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(dir+"-other", dir); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadMemoryEntries(ctx, cmd, allow); err == nil {
		t.Fatal("accepted linked source directory")
	}
}
