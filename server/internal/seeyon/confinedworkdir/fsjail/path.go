// Package fsjail confines an agent process to one directory.
//
// An empty configuration leaves the process unsandboxed, which is the
// historical behavior. A set root is enforced by the operating system at
// process start: the agent is not asked for approval, and a request to read
// or write outside the root is denied.
package fsjail

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const maxPathLength = 4096

// Spec is the directory confinement applied to one agent process.
//
// Root is the only user working directory. Writable holds daemon-owned
// directories the process still needs (this task's env root, credential
// helpers), each coding CLI's own config directory, and fixed build caches
// such as ~/.m2 when they exist. WritableFiles holds credential files that
// live directly in the home directory, such as ~/.claude.json. ReadOnly holds
// install prefixes the process may execute but not modify, plus fixed
// toolchain homes such as ~/.nvm.
type Spec struct {
	Root          string
	Writable      []string
	WritableFiles []string
	ReadOnly      []string
}

// ApplyArg is the private argv the linux helper uses to apply landlock and
// then exec the real command. It is not a user-facing subcommand.
const ApplyArg = "__multica_apply_fs_jail"

// CleanSyntax checks an absolute directory string without touching the
// filesystem. The server stores the result; the daemon resolves it on the
// machine that will run the agent.
func CleanSyntax(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("限定目录不能为空")
	}
	if strings.ContainsRune(path, 0) || strings.ContainsAny(path, "\r\n") {
		return "", errors.New("限定目录不能包含换行或空字符")
	}
	if !strings.HasPrefix(path, "/") {
		return "", errors.New("限定目录必须是 runtime 所在电脑上的绝对路径")
	}
	if strings.ContainsAny(path, "\\\"();") {
		return "", errors.New("限定目录包含无法安全限制的字符")
	}
	cleaned := filepath.Clean(path)
	if cleaned == "/" || cleaned == "." {
		return "", errors.New("限定目录不能是文件系统根目录")
	}
	if len(cleaned) > maxPathLength {
		return "", errors.New("限定目录过长")
	}
	return cleaned, nil
}

// Resolve checks that path exists as a directory on this machine and returns
// its symlink-resolved absolute form. The daemon uses that form as the jail
// root so a symlink cannot point the confinement at a different tree.
func Resolve(path string) (string, error) {
	cleaned, err := CleanSyntax(path)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(cleaned)
	if err != nil {
		return "", fmt.Errorf("限定目录 %q 不存在: %w", cleaned, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// EvalSymlinks below resolves it; this branch only documents that a
		// symlink is accepted when its target is a directory inside the check.
	}
	real, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return "", fmt.Errorf("限定目录 %q 无法解析: %w", cleaned, err)
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return "", fmt.Errorf("限定目录 %q 无法转为绝对路径: %w", cleaned, err)
	}
	real = filepath.Clean(real)
	if real == "/" || real == string(filepath.Separator) {
		return "", errors.New("限定目录不能是文件系统根目录")
	}
	info, err = os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("限定目录 %q 不存在: %w", real, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("限定目录 %q 不是目录", real)
	}
	return real, nil
}

// Within reports whether path is root or a descendant of root.
// Both arguments must already be cleaned absolute paths.
func Within(path, root string) bool {
	path = filepath.Clean(path)
	root = filepath.Clean(root)
	if path == root {
		return true
	}
	sep := string(filepath.Separator)
	return strings.HasPrefix(path, root+sep)
}

// InstallPrefix is the directory a CLI needs to read in order to start.
// A binary in .../bin/name yields the parent of bin, unless that parent is
// the filesystem root — allowing "/" would undo the jail. Other layouts yield
// the directory that contains the binary.
//
// A prefix that is the user's home, or a direct child of it (~/.local, ~/bin's
// parent), is narrowed to the directory that contains the resolved binary.
// Otherwise a CLI installed in ~/bin or ~/.local/bin would make the whole home
// or ~/.local readable.
func InstallPrefix(exe string) string {
	home, _ := os.UserHomeDir()
	return installPrefix(exe, home)
}

func installPrefix(exe, home string) string {
	real := resolveInstallPath(exe)
	if real == "" {
		return ""
	}
	return narrowHomeInstallPrefix(prefixOfResolved(real), real, home)
}

func resolveInstallPath(exe string) string {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return ""
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		real = exe
	}
	if abs, absErr := filepath.Abs(real); absErr == nil {
		real = abs
	}
	return filepath.Clean(real)
}

func prefixOfResolved(real string) string {
	dir := filepath.Dir(real)
	if filepath.Base(dir) == "bin" || filepath.Base(dir) == "Bin" {
		parent := filepath.Dir(dir)
		if parent != "" && parent != "/" && parent != dir && parent != string(filepath.Separator) {
			return parent
		}
		if dir != "/" && dir != "." && dir != string(filepath.Separator) {
			return dir
		}
		return ""
	}
	if dir == "/" || dir == "." || dir == string(filepath.Separator) {
		return ""
	}
	return dir
}

// narrowHomeInstallPrefix refuses a prefix that is the home directory or one
// of its immediate children. The fallback is the directory containing the
// resolved binary. If that directory is still the home directory, no prefix is
// allowed.
func narrowHomeInstallPrefix(prefix, resolved, home string) string {
	home = filepath.Clean(strings.TrimSpace(home))
	if prefix == "" || home == "" || home == "/" || home == "." {
		return prefix
	}
	if prefix != home && filepath.Dir(prefix) != home {
		return prefix
	}
	dir := filepath.Dir(resolved)
	if dir == "" || dir == home || dir == "/" || dir == "." || dir == string(filepath.Separator) {
		return ""
	}
	return dir
}
