//go:build darwin

package taskidentity

import (
	"os"

	"golang.org/x/sys/unix"
)

func readProcess(pid int) (process, error) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return process{}, err
	}
	if int(p.Proc.P_pid) != pid {
		return process{}, os.ErrNotExist
	}
	return process{pid, int(p.Eproc.Ppid), uint64(p.Proc.P_starttime.Sec)*1000000 + uint64(p.Proc.P_starttime.Usec)}, nil
}
