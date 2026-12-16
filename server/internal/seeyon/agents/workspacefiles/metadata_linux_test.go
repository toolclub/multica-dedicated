//go:build linux

package workspacefiles

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestExtendedMetadataStaysReadonly(t *testing.T) {
	for _, directory := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "directory"}[directory], func(t *testing.T) {
			root, c := fixture(t, "rules")
			target := filepath.Join(root, "AGENTS.md")
			if directory {
				target = root
			}
			if err := unix.Setxattr(target, "user.multica-test", []byte("preserve"), 0); err != nil {
				t.Skipf("xattrs unavailable: %v", err)
			}
			r, err := Execute(context.Background(), c, allow)
			if err != nil || r.Writable || r.ReadonlyReason != "workspace_file_metadata_unsupported" {
				t.Fatalf("extended metadata not protected: %+v %v", r, err)
			}
			c.Action = "write"
			c.Content = "new"
			c.ExpectedChecksum = r.Checksum
			if _, err = Execute(context.Background(), c, allow); err == nil {
				t.Fatal("extended metadata lost")
			}
		})
	}
}

func TestPrivilegedRuntimePreservesMountedFileOwnership(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires privileged Docker runtime")
	}
	root, c := fixture(t, "rules")
	path := filepath.Join(root, "AGENTS.md")
	if err := os.Chown(path, 501, 20); err != nil {
		t.Fatal(err)
	}
	r, err := Execute(context.Background(), c, allow)
	if err != nil || !r.Writable {
		t.Fatalf("host owned plain file: %+v %v", r, err)
	}
	c.Action = "write"
	c.Content = "new"
	c.ExpectedChecksum = r.Checksum
	if _, err = Execute(context.Background(), c, allow); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != 501 || stat.Gid != 20 || info.Mode().Perm() != 0640 {
		t.Fatalf("ownership changed: uid=%d gid=%d mode=%o", stat.Uid, stat.Gid, info.Mode().Perm())
	}
}
