//go:build linux

package fsjail

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446
)

func Supported() error {
	abi, err := landlockABI()
	if err != nil || abi < 1 {
		return fmt.Errorf("限定目录: 这台 Linux 内核不支持 landlock，无法限制目录: %w", err)
	}
	return nil
}

func ApplyAndExec(args []string) error {
	root, writable, readOnly, command, err := parseHelperArgs(args)
	if err != nil {
		return err
	}
	// Landlock and no_new_privs are thread-local. Keep policy installation
	// and exec on this thread; never return a restricted thread to Go's pool.
	// This entry point is a dedicated helper that exits if exec fails.
	runtime.LockOSThread()
	if err := applyLandlock(Spec{Root: root, Writable: writable, ReadOnly: readOnly}); err != nil {
		return err
	}
	return unix.Exec(command[0], command, os.Environ())
}

func apply(cmd *exec.Cmd, spec Spec) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("限定目录: 找不到 multica 程序: %w", err)
	}
	if _, err := existingDirs(append(append([]string{spec.Root}, spec.Writable...), spec.ReadOnly...)); err != nil {
		return err
	}
	args := []string{self, ApplyArg, "--root", spec.Root}
	for _, path := range spec.Writable {
		if strings.TrimSpace(path) == "" {
			continue
		}
		args = append(args, "--write", path)
	}
	for _, path := range spec.WritableFiles {
		if strings.TrimSpace(path) == "" {
			continue
		}
		args = append(args, "--write", path)
	}
	for _, path := range spec.ReadOnly {
		if strings.TrimSpace(path) == "" {
			continue
		}
		args = append(args, "--read", path)
	}
	args = append(args, "--", cmd.Path)
	args = append(args, cmd.Args[1:]...)
	cmd.Path = self
	cmd.Args = args
	return nil
}

func parseHelperArgs(args []string) (root string, writable, readOnly, command []string, err error) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--":
			command = args[i+1:]
			i = len(args)
		case "--root":
			i++
			if i >= len(args) {
				return "", nil, nil, nil, fmt.Errorf("限定目录: --root 缺少路径")
			}
			root = args[i]
		case "--write":
			i++
			if i >= len(args) {
				return "", nil, nil, nil, fmt.Errorf("限定目录: --write 缺少路径")
			}
			writable = append(writable, args[i])
		case "--read":
			i++
			if i >= len(args) {
				return "", nil, nil, nil, fmt.Errorf("限定目录: --read 缺少路径")
			}
			readOnly = append(readOnly, args[i])
		default:
			return "", nil, nil, nil, fmt.Errorf("限定目录: 无法识别参数 %q", args[i])
		}
	}
	if root == "" || len(command) == 0 || command[0] == "" {
		return "", nil, nil, nil, fmt.Errorf("限定目录: helper 缺少根目录或命令")
	}
	return root, writable, readOnly, command, nil
}

func applyLandlock(spec Spec) error {
	abi, err := landlockABI()
	if err != nil || abi < 1 {
		return fmt.Errorf("限定目录: landlock 不可用: %w", err)
	}
	handled := landlockHandledAccess(abi)
	attr := unix.LandlockRulesetAttr{Handled_access_fs: handled}
	fd, err := landlockCreateRuleset(&attr, 8, 0)
	if err != nil {
		return fmt.Errorf("限定目录: 创建 landlock 规则失败: %w", err)
	}
	defer unix.Close(fd)

	readExec := landlockReadExec(handled)
	write := handled
	if err := landlockAllow(fd, spec.Root, write); err != nil {
		return err
	}
	for _, path := range spec.Writable {
		if err := landlockAllow(fd, path, write); err != nil {
			return err
		}
	}
	for _, path := range spec.ReadOnly {
		if err := landlockAllow(fd, path, readExec); err != nil {
			return err
		}
	}
	for _, path := range linuxBuiltinPaths() {
		if _, statErr := os.Stat(path); statErr != nil {
			continue
		}
		_, writable := linuxBuiltinAccess(path)
		access := readExec
		if writable {
			access = write
		}
		if err := landlockAllow(fd, path, access); err != nil {
			return err
		}
	}
	if err := landlockRestrictSelf(fd); err != nil {
		return fmt.Errorf("限定目录: 启用 landlock 失败: %w", err)
	}
	return nil
}

func landlockReadExec(handled uint64) uint64 {
	const (
		execute = unix.LANDLOCK_ACCESS_FS_EXECUTE
		read    = unix.LANDLOCK_ACCESS_FS_READ_FILE
		readDir = unix.LANDLOCK_ACCESS_FS_READ_DIR
	)
	return handled & (execute | read | readDir)
}

func landlockHandledAccess(abi int) uint64 {
	// ABI 1 covers execute through make_sym (bits 0–12).
	var handled uint64
	for bit := 0; bit <= 12; bit++ {
		handled |= 1 << bit
	}
	if abi >= 2 {
		handled |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		handled |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	return handled
}

func landlockABI() (int, error) {
	r0, _, e := unix.Syscall(sysLandlockCreateRuleset, 0, 0, uintptr(unix.LANDLOCK_CREATE_RULESET_VERSION))
	if e != 0 {
		return 0, e
	}
	return int(r0), nil
}

func landlockCreateRuleset(attr *unix.LandlockRulesetAttr, size uintptr, flags int) (int, error) {
	r0, _, e := unix.Syscall(sysLandlockCreateRuleset, uintptr(unsafe.Pointer(attr)), size, uintptr(flags))
	if e != 0 {
		return -1, e
	}
	return int(r0), nil
}

func landlockAllow(rulesetFd int, path string, access uint64) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("限定目录: 打开 %q 失败: %w", path, err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("限定目录: 读取 %q 的类型失败: %w", path, err)
	}
	access = landlockAccessForKind(access, st.Mode&unix.S_IFMT == unix.S_IFDIR)
	if access == 0 {
		return fmt.Errorf("限定目录: %q 没有可用的访问权限", path)
	}
	rule := unix.LandlockPathBeneathAttr{
		Allowed_access: access,
		Parent_fd:      int32(fd),
	}
	_, _, e := unix.Syscall6(
		sysLandlockAddRule,
		uintptr(rulesetFd),
		uintptr(unix.LANDLOCK_RULE_PATH_BENEATH),
		uintptr(unsafe.Pointer(&rule)),
		0, 0, 0,
	)
	if e != 0 {
		return fmt.Errorf("限定目录: 添加 %q 的规则失败: %w", path, e)
	}
	return nil
}

func landlockRestrictSelf(rulesetFd int) error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set no_new_privs: %w", err)
	}
	_, _, e := unix.Syscall(sysLandlockRestrictSelf, uintptr(rulesetFd), 0, 0)
	if e != 0 {
		return e
	}
	return nil
}
