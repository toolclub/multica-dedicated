//go:build !windows

package taskidentity

import (
	"fmt"
	"os"
	"syscall"
)

func securePath(path string, dir bool) error {
	mode := os.FileMode(0600)
	if dir {
		mode = 0700
	}
	return os.Chmod(path, mode)
}

func checkPrivate(path string) error {
	s, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := s.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) || s.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("task identity: unsafe private path")
	}
	return nil
}
