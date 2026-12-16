//go:build !darwin && !linux

package fsjail

import (
	"fmt"
	"os/exec"
	"runtime"
)

func Supported() error {
	return fmt.Errorf("限定目录: %s 上还不能限制文件系统，已拒绝运行以免退回不限制的状态", runtime.GOOS)
}

func ApplyAndExec(_ []string) error {
	return Supported()
}

func apply(_ *exec.Cmd, _ Spec) error {
	return Supported()
}
