package workspaceskills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// PiDirectory resolves workspace-compose's standard alias before task writes,
// so the existing manifest and managed-path checks use physical owned paths.
func PiDirectory(workDir string) (string, error) {
	native := filepath.Join(workDir, ".pi", "skills")
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	parent, err := root.Lstat(".pi")
	if errors.Is(err, os.ErrNotExist) {
		return native, nil
	}
	if err != nil {
		return "", err
	}
	if !parent.IsDir() || parent.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("Pi workspace configuration must be a real directory")
	}
	info, err := root.Lstat(filepath.Join(".pi", "skills"))
	if errors.Is(err, os.ErrNotExist) {
		return native, nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return native, nil
	}
	target, err := root.Readlink(filepath.Join(".pi", "skills"))
	if err != nil {
		return "", err
	}
	canonical := filepath.Join(".agents", "skills")
	if filepath.IsAbs(target) || filepath.Clean(filepath.Join(".pi", target)) != canonical {
		return "", fmt.Errorf("Pi workspace skills alias must point to .agents/skills")
	}
	for _, directory := range []string{".agents", canonical} {
		info, err := root.Lstat(directory)
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("Pi canonical skills must use real workspace directories")
		}
	}
	return filepath.Join(workDir, canonical), nil
}
