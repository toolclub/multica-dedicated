package fsjail

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Wrap rewrites cmd so the process and its children can read and write Root
// and Writable, and can read ReadOnly plus the operating-system locations
// required to start a CLI. An empty Root leaves cmd unchanged.
//
// On failure the caller must not start the original command: running it
// unsandboxed is the outcome this package exists to prevent.
func Wrap(cmd *exec.Cmd, spec Spec) error {
	if cmd == nil {
		return fmt.Errorf("限定目录: 缺少要启动的进程")
	}
	if strings.TrimSpace(spec.Root) == "" {
		return nil
	}
	if err := Supported(); err != nil {
		return err
	}
	return apply(cmd, spec)
}

func existingDirs(paths []string) ([]string, error) {
	var out []string
	seen := map[string]struct{}{}
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("限定目录: 无法访问 %q: %w", path, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("限定目录: %q 不是目录", path)
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	return out, nil
}
