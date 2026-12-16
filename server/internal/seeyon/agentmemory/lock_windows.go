//go:build windows

package agentmemory

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
)

func tryFileLock(f *os.File, shared bool) (bool, error) {
	flag := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if !shared {
		flag |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err := windows.LockFileEx(windows.Handle(f.Fd()), flag, 0, 1, 0, &windows.Overlapped{})
	if err == nil {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return false, nil
	}
	return false, err
}
func unlockFile(f *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
}
