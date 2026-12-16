// Package confinedworkdir is the Seeyon-only limit that keeps an agent inside
// one directory. Community packages call Resolve and JailSpec; they do not
// own the rules.
package confinedworkdir

import (
	"fmt"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/seeyon/confinedworkdir/fsjail"
)

// CleanSyntax checks a directory string before it is stored. The daemon
// resolves it on the runtime machine.
func CleanSyntax(path string) (string, error) {
	return fsjail.CleanSyntax(path)
}

// Resolve returns the directory a configured agent must run in.
// An empty configured path returns "" and a nil error, which keeps the
// upstream working directory. localAbs and localReal describe a project
// local directory when one is attached; worktree means that attachment
// asked for a parallel worktree.
func Resolve(configured, localAbs, localReal string, worktree bool) (string, error) {
	raw := strings.TrimSpace(configured)
	if raw == "" {
		return "", nil
	}
	if err := fsjail.Supported(); err != nil {
		return "", err
	}
	root, err := fsjail.Resolve(raw)
	if err != nil {
		return "", err
	}
	if worktree {
		return "", fmt.Errorf("限定目录 %s 不能和项目目录的并行 worktree 一起用。请改成原地执行，或清空限定目录", root)
	}
	if strings.TrimSpace(localReal) != "" && !fsjail.Within(localReal, root) {
		return "", fmt.Errorf("项目本地目录 %s 在限定目录 %s 之外，任务已拒绝", localAbs, root)
	}
	return root, nil
}

// JailSpec is the process restriction for a resolved root. It includes the
// task env, the CLI install prefix, and each coding CLI's own login config.
func JailSpec(root, envRoot, credDir, agentExe, sessionStateDir string) *fsjail.Spec {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	writable := []string{envRoot}
	// Only daemon-created per-agent state, never arbitrary custom_env paths.
	if sessionStateDir != "" {
		writable = append(writable, sessionStateDir)
	}
	if strings.TrimSpace(credDir) != "" {
		writable = append(writable, credDir)
	}
	var readOnly []string
	if prefix := fsjail.InstallPrefix(agentExe); prefix != "" {
		readOnly = append(readOnly, prefix)
	}
	if self, err := os.Executable(); err == nil {
		if prefix := fsjail.InstallPrefix(self); prefix != "" {
			readOnly = append(readOnly, prefix)
		}
	}
	cliDirs, cliFiles := fsjail.CLIStatePaths()
	writable = append(writable, cliDirs...)
	toolRead, toolWrite := fsjail.ToolPaths()
	readOnly = append(readOnly, toolRead...)
	writable = append(writable, toolWrite...)
	return &fsjail.Spec{
		Root:          root,
		Writable:      writable,
		WritableFiles: cliFiles,
		ReadOnly:      readOnly,
	}
}
