//go:build !linux

package workspacefiles

import "os"

// Native macOS ACLs are not equivalent to mode bits; do not replace a file
// until an ACL-preserving native implementation is available.
const NativeWrites = false

func plainMetadata(*os.Root) bool { return false }
func preserveGroup(*os.Root, string, os.FileInfo) error {
	return failure("workspace_file_metadata_unsupported")
}
