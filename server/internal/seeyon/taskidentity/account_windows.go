//go:build windows

package taskidentity

import "golang.org/x/sys/windows"

func accountHome() (string, error) { return windows.GetCurrentProcessToken().GetUserProfileDirectory() }

func isRootProcess(pid int) bool { return pid <= 1 || pid == 4 }
