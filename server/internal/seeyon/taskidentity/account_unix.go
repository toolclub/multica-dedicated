//go:build !windows

package taskidentity

import (
	"os"
	"os/user"
	"strconv"
)

func accountHome() (string, error) {
	u, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

func isRootProcess(pid int) bool { return pid <= 1 }
