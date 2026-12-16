//go:build !windows

package workspacefiles

import (
	"golang.org/x/sys/unix"
	"os"
	"syscall"
)

func openFileNoFollow(root *os.Root, name string, flag int, mode os.FileMode) (*os.File, error) {
	return root.OpenFile(name, flag|unix.O_NOFOLLOW|unix.O_NONBLOCK, mode)
}
func tryLock(f *os.File) bool { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil }
func unlock(f *os.File)       { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN) }

const Supported = true

func ownedFile(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && (stat.Uid == uint32(os.Geteuid()) || os.Geteuid() == 0)
}

func singleLink(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
