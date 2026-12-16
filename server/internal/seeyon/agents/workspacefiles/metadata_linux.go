//go:build linux

package workspacefiles

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

const NativeWrites = true

// Extended ACLs, capabilities and arbitrary xattrs must not disappear during
// atomic replacement. This first implementation admits plain files only and
// also rejects inherited directory ACLs on newly created replacement files.
func plainMetadata(root *os.Root) bool {
	for _, path := range []string{".", "AGENTS.md"} {
		f, err := openFileNoFollow(root, path, os.O_RDONLY, 0)
		if err != nil {
			return false
		}
		size, err := unix.Flistxattr(int(f.Fd()), nil)
		_ = f.Close()
		if err != nil || size != 0 {
			return false
		}
	}
	return true
}

func preserveGroup(root *os.Root, path string, original os.FileInfo) error {
	stat, ok := original.Sys().(*syscall.Stat_t)
	if !ok {
		return failure("workspace_file_metadata_unsupported")
	}
	f, err := openFileNoFollow(root, path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil {
		return err
	}
	currentStat, ok := current.Sys().(*syscall.Stat_t)
	if !ok {
		return failure("workspace_file_metadata_unsupported")
	}
	if currentStat.Gid != stat.Gid || currentStat.Uid != stat.Uid {
		return f.Chown(int(stat.Uid), int(stat.Gid))
	}
	return nil
}
