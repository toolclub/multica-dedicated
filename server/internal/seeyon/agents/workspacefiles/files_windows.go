//go:build windows

package workspacefiles

import (
	"errors"
	"os"
)

// A Windows implementation needs handle-level reparse and atomic replacement
// tests before advertising writes. Unsupported clients remain read-only in UI.
func openFileNoFollow(*os.Root, string, int, os.FileMode) (*os.File, error) {
	return nil, errors.New("workspace_file_runtime_unsupported")
}
func tryLock(*os.File) bool { return false }
func unlock(*os.File)       {}

const Supported = false

func ownedFile(os.FileInfo) bool { return false }

func singleLink(os.FileInfo) bool { return false }
