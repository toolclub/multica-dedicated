//go:build windows

package taskidentity

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func readProcess(pid int) (process, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return process{}, os.ErrNotExist
		}
		return process{}, err
	}
	defer windows.CloseHandle(h)
	var c, e, k, u windows.Filetime
	if err = windows.GetProcessTimes(h, &c, &e, &k, &u); err != nil {
		return process{}, err
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return process{}, err
	}
	defer windows.CloseHandle(snap)
	p := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	err = windows.Process32First(snap, &p)
	for err == nil {
		if int(p.ProcessID) == pid {
			return process{pid, int(p.ParentProcessID), uint64(c.HighDateTime)<<32 | uint64(c.LowDateTime)}, nil
		}
		err = windows.Process32Next(snap, &p)
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return process{}, os.ErrNotExist
	}
	return process{}, err
}
