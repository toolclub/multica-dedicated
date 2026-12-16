package workspacefiles

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Open each directory independently and pin its inode. Never traverse a link
// into a different set of documents, including a sibling inside the workspace.
func openMemoryDirectory(parent *os.Root, name string) (*os.Root, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, failure("workspace_file_path_denied")
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, failure("workspace_file_unreadable")
	}
	opened, err := child.Stat(".")
	if err != nil || !os.SameFile(before, opened) {
		child.Close()
		return nil, failure("workspace_file_changed")
	}
	return child, nil
}

func ReadMemoryEntries(ctx context.Context, cmd protocol.WorkspaceFileCommand, permit func(context.Context) error) (*protocol.WorkspaceMemoryImport, error) {
	if !Supported || cmd.Action != "import_memory" || cmd.Path != protocol.WorkspaceMemoryEntriesPath || !filepath.IsAbs(cmd.Root) || filepath.Dir(filepath.Clean(cmd.Root)) == filepath.Clean(cmd.Root) {
		return nil, failure("workspace_file_path_denied")
	}
	if ctx.Err() != nil || permit == nil || permit(ctx) != nil {
		return nil, failure("workspace_file_authorization_revoked")
	}
	info, err := os.Lstat(cmd.Root)
	if err != nil || !info.IsDir() {
		return nil, failure("workspace_file_root_unavailable")
	}
	root, err := os.OpenRoot(cmd.Root)
	if err != nil {
		return nil, failure("workspace_file_root_unavailable")
	}
	defer root.Close()
	if err = verifyRoot(root, cmd.Root, info); err != nil {
		return nil, err
	}
	out := &protocol.WorkspaceMemoryImport{Documents: []protocol.WorkspaceMemoryDocument{}}
	parent := root
	for _, name := range []string{".memory", "entries"} {
		child, e := openMemoryDirectory(parent, name)
		if errors.Is(e, os.ErrNotExist) {
			return out, nil
		}
		if e != nil {
			return nil, failure("workspace_file_path_denied")
		}
		defer child.Close()
		parent = child
	}
	dir, err := parent.Open(".")
	if err != nil {
		return nil, failure("workspace_file_unreadable")
	}
	defer dir.Close()
	items, err := dir.ReadDir(4097)
	if err != nil && err != io.EOF {
		return nil, failure("workspace_file_unreadable")
	}
	if len(items) > 4096 {
		return nil, failure("workspace_memory_directory_too_large")
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name() > items[j].Name() })
	total := 0
	for _, item := range items {
		if ctx.Err() != nil {
			return nil, failure("workspace_file_lease_expired")
		}
		name := item.Name()
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		if len(out.Documents) >= protocol.MaxWorkspaceMemoryFiles || !item.Type().IsRegular() || !protocol.ValidWorkspaceMemoryName(name) {
			out.Skipped++
			continue
		}
		raw, ok := readMemoryDocument(parent, name, protocol.MaxWorkspaceMemoryBytes-total)
		if !ok {
			out.Skipped++
			continue
		}
		total += len(raw)
		out.Documents = append(out.Documents, protocol.WorkspaceMemoryDocument{Name: name, Content: string(raw)})
	}
	if err = verifyRoot(root, cmd.Root, info); err != nil {
		return nil, err
	}
	current, err := root.Lstat(protocol.WorkspaceMemoryEntriesPath)
	opened, openErr := parent.Stat(".")
	if err != nil || openErr != nil || !os.SameFile(current, opened) {
		return nil, failure("workspace_file_changed")
	}
	if ctx.Err() != nil || permit(ctx) != nil {
		return nil, failure("workspace_file_authorization_revoked")
	}
	return out, nil
}

func readMemoryDocument(dir *os.Root, name string, remaining int) ([]byte, bool) {
	before, err := dir.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || !singleLink(before) || before.Size() > agentmemory.MaxContentBytes || before.Size() > int64(remaining) {
		return nil, false
	}
	file, err := openFileNoFollow(dir, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	start, err := file.Stat()
	if err != nil || !os.SameFile(before, start) || !start.Mode().IsRegular() || !singleLink(start) {
		return nil, false
	}
	bytes, err := io.ReadAll(io.LimitReader(file, int64(min(remaining, agentmemory.MaxContentBytes))+1))
	end, statErr := file.Stat()
	if err != nil || statErr != nil || int64(len(bytes)) != start.Size() || int64(len(bytes)) != end.Size() || len(bytes) > remaining || len(bytes) > agentmemory.MaxContentBytes || !singleLink(end) || !start.ModTime().Equal(end.ModTime()) || !utf8.Valid(bytes) {
		return nil, false
	}
	return bytes, true
}
