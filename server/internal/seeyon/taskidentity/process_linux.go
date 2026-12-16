//go:build linux

package taskidentity

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func readProcess(pid int) (process, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return process{}, err
	}
	s := string(b)
	end := strings.LastIndex(s, ") ")
	if end < 0 {
		return process{}, fmt.Errorf("invalid process stat")
	}
	f := strings.Fields(s[end+2:])
	if len(f) < 20 {
		return process{}, fmt.Errorf("short process stat")
	}
	parent, err := strconv.Atoi(f[1])
	if err != nil {
		return process{}, err
	}
	birth, err := strconv.ParseUint(f[19], 10, 64)
	return process{pid, parent, birth}, err
}
