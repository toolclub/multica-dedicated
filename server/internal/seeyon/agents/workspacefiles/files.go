// Package workspacefiles performs bounded, non-model workspace guidance IO.
package workspacefiles

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const MaxBytes = 64 << 10

func failure(code string) error { return errors.New(code) }
func missingPath(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func checksum(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

// Read uses an opened root descriptor; symlinks and nonregular files are never
// interpreted as another editable document.
func read(root *os.Root) ([]byte, os.FileInfo, error) {
	before, err := root.Lstat("AGENTS.md")
	if missingPath(err) {
		return nil, nil, failure("workspace_file_missing")
	}
	if err != nil {
		return nil, nil, failure("workspace_file_unreadable")
	}
	if !before.Mode().IsRegular() {
		return nil, nil, failure("workspace_file_not_regular")
	}
	f, err := openFileNoFollow(root, "AGENTS.md", os.O_RDONLY, 0)
	if err != nil {
		return nil, nil, failure("workspace_file_unreadable")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return nil, nil, failure("workspace_file_changed")
	}
	if info.Size() > MaxBytes {
		return nil, nil, failure("workspace_file_too_large")
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, nil, failure("workspace_file_unreadable")
	}
	if len(raw) > MaxBytes {
		return nil, nil, failure("workspace_file_too_large")
	}
	if !utf8.Valid(raw) || strings.ContainsRune(string(raw), 0) {
		return nil, nil, failure("workspace_file_invalid_text")
	}
	return raw, info, nil
}

func managedReason(raw []byte) string {
	text := strings.TrimPrefix(string(raw), "\ufeff")
	// These are actual composer delimiters, not broad keyword matches.
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "<!-- workspace-compose:") && strings.HasSuffix(line, " -->") {
			return "workspace_file_generated"
		}
	}
	first := strings.ToLower(strings.TrimSpace(strings.SplitN(text, "\n", 2)[0]))
	if strings.HasPrefix(first, "<!-- generated") || strings.HasPrefix(first, "<!-- auto-generated") || strings.HasPrefix(first, "<!-- imported") || first == "# installed agent guidance" {
		return "workspace_file_generated"
	}
	return ""
}

func result(raw []byte) *protocol.WorkspaceFileResult {
	reason := managedReason(raw)
	source := "workspace"
	if reason != "" {
		source = "generated"
	}
	return &protocol.WorkspaceFileResult{Path: "AGENTS.md", Content: string(raw), Checksum: checksum(raw), ReadAt: time.Now().UTC().Format(time.RFC3339Nano), Writable: reason == "", ReadonlyReason: reason, Source: source, Scope: "workspace"}
}

func verifyRoot(root *os.Root, path string, opened os.FileInfo) error {
	actual, err := root.Stat(".")
	if err != nil && !missingPath(err) {
		return failure("workspace_file_unreadable")
	}
	if err != nil || !os.SameFile(actual, opened) {
		return failure("workspace_file_root_changed")
	}
	current, err := os.Lstat(path)
	if err != nil && !missingPath(err) {
		return failure("workspace_file_unreadable")
	}
	if err != nil || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(current, opened) {
		return failure("workspace_file_root_changed")
	}
	return nil
}

func writableFile(root *os.Root, info os.FileInfo) bool {
	parent, err := root.Stat(".")
	return NativeWrites && err == nil && ownedFile(info) && ownedFile(parent) && info.Mode().Perm()&0200 != 0 && parent.Mode().Perm()&0300 == 0300 && plainMetadata(root)
}

// Execute asks the server for fresh authorization immediately before read/write.
// The caller supplies a monotonic deadline bounded by the claim round trip.
func Execute(ctx context.Context, command protocol.WorkspaceFileCommand, permit func(context.Context) error) (*protocol.WorkspaceFileResult, error) {
	if command.Path != "AGENTS.md" || !filepath.IsAbs(command.Root) || command.Root == filepath.VolumeName(command.Root)+string(filepath.Separator) {
		return nil, failure("workspace_file_path_denied")
	}
	if command.Action != "read" && command.Action != "write" {
		return nil, failure("workspace_file_action_denied")
	}
	if command.Action == "write" && (len(command.Content) > MaxBytes || strings.TrimSpace(command.Content) == "" || !utf8.ValidString(command.Content) || strings.ContainsRune(command.Content, 0)) {
		return nil, failure("workspace_file_invalid_text")
	}
	if permit == nil {
		return nil, failure("workspace_file_authorization_required")
	}
	info, err := os.Lstat(command.Root)
	if missingPath(err) || (err == nil && !info.IsDir()) {
		return nil, failure("workspace_file_root_invalid")
	}
	if err != nil {
		return nil, failure("workspace_file_unreadable")
	}
	root, err := os.OpenRoot(command.Root)
	if missingPath(err) {
		return nil, failure("workspace_file_root_invalid")
	}
	if err != nil {
		return nil, failure("workspace_file_unreadable")
	}
	defer root.Close()
	rootInfo := info
	if err = verifyRoot(root, command.Root, rootInfo); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, failure("workspace_file_lease_expired")
	}
	if err = permit(ctx); err != nil {
		return nil, failure("workspace_file_authorization_revoked")
	}
	if err = verifyRoot(root, command.Root, rootInfo); err != nil {
		return nil, err
	}
	if command.Action == "read" {
		raw, fileInfo, err := read(root)
		if err != nil {
			return nil, err
		}
		output := result(raw)
		if output.Writable && !writableFile(root, fileInfo) {
			output.Writable = false
			output.ReadonlyReason = "workspace_file_readonly"
			if !NativeWrites || !plainMetadata(root) {
				output.ReadonlyReason = "workspace_file_metadata_unsupported"
			}
		}
		return output, nil
	}
	lock, err := openFileNoFollow(root, ".multica-workspace-file.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, failure("workspace_file_lock_unavailable")
	}
	defer lock.Close()
	info, err = lock.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, failure("workspace_file_lock_unavailable")
	}
	if !tryLock(lock) {
		return nil, failure("workspace_file_busy")
	}
	defer unlock(lock)
	raw, original, err := read(root)
	if err != nil {
		return nil, err
	}
	if managedReason(raw) != "" {
		return nil, failure("workspace_file_generated")
	}
	if !writableFile(root, original) {
		if !NativeWrites || !plainMetadata(root) {
			return nil, failure("workspace_file_metadata_unsupported")
		}
		return nil, failure("workspace_file_readonly")
	}
	if checksum(raw) != command.ExpectedChecksum {
		return nil, failure("workspace_file_conflict")
	}
	// Managed markers cannot be introduced via the raw editor. In particular,
	// this prevents an edit from impersonating an owned composer source.
	if managedReason([]byte(command.Content)) != "" {
		return nil, failure("workspace_file_generated")
	}
	temp := ".multica-agents-" + uuid.NewString() + ".tmp"
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, failure("workspace_file_write_failed")
	}
	defer root.Remove(temp)
	if _, err = f.WriteString(command.Content); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return nil, failure("workspace_file_write_failed")
	}
	// Recheck both inode and digest after preparation and immediately before
	// replacement. Never hold a stale read while waiting for network permission.
	if err = permit(ctx); err != nil {
		return nil, failure("workspace_file_authorization_revoked")
	}
	if ctx.Err() != nil {
		return nil, failure("workspace_file_lease_expired")
	}
	if err = verifyRoot(root, command.Root, rootInfo); err != nil {
		return nil, err
	}
	latest, latestInfo, err := read(root)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(original, latestInfo) || checksum(latest) != command.ExpectedChecksum {
		return nil, failure("workspace_file_conflict")
	}
	if !writableFile(root, latestInfo) {
		return nil, failure("workspace_file_metadata_unsupported")
	}
	if err = preserveGroup(root, temp, original); err != nil {
		return nil, failure("workspace_file_metadata_unsupported")
	}
	if err = root.Chmod(temp, original.Mode().Perm()&0777); err != nil {
		return nil, failure("workspace_file_write_failed")
	}
	if err = root.Rename(temp, "AGENTS.md"); err != nil {
		return nil, failure("workspace_file_write_failed")
	}
	verified, _, err := read(root)
	if err != nil || string(verified) != command.Content {
		return nil, failure("workspace_file_result_unconfirmed")
	}
	return result(verified), nil
}
