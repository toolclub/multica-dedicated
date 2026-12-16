//go:build darwin

package processtree

import (
	"errors"
	"syscall"
	"testing"
)

func TestFinishProcessGroupRequiresProofAfterPermissionError(t *testing.T) {
	const pid = 123
	for _, tc := range []struct {
		name  string
		final error
		want  error
	}{
		{"exiting group disappears", syscall.ESRCH, nil},
		{"permission still denied", syscall.EPERM, syscall.EPERM},
		{"group still exists", nil, syscall.EPERM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probed, attempted := false, false
			signal := func(target int, sig syscall.Signal) error {
				if target != pid {
					t.Fatalf("unexpected signal target %d", target)
				}
				switch sig {
				case 0:
					if attempted {
						return tc.final
					}
					probed = true
				case syscall.SIGKILL:
					if !probed || attempted {
						t.Fatal("unexpected kill attempt")
					}
					attempted = true
				default:
					t.Fatalf("unexpected signal %v", sig)
				}
				return syscall.EPERM
			}
			err := finishProcessGroup(pid, signal, 0)
			if !attempted || !errors.Is(err, tc.want) {
				t.Fatalf("finish = %v, want %v", err, tc.want)
			}
		})
	}
}
