//go:build !windows

package agentmemory

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
)

func tryFileLock(f *os.File, shared bool) (bool, error) {
	flag := unix.LOCK_EX
	if shared {
		flag = unix.LOCK_SH
	}
	err := unix.Flock(int(f.Fd()), flag|unix.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return false, nil
	}
	return false, err
}
func unlockFile(f *os.File) { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN) }
