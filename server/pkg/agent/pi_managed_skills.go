package agent

import (
	"errors"
	"os"
	"path/filepath"
)

func validatePiManagedSkillPaths(paths []string) ([]string, error) {
	var validated []string
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		path = filepath.Clean(path)
		if !filepath.IsAbs(path) || filepath.Base(path) != "SKILL.md" {
			return nil, errors.New("Pi managed skills require exact absolute SKILL.md files")
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("Pi managed skill file is unavailable or not a regular file")
		}
		if !seen[path] {
			seen[path] = true
			validated = append(validated, path)
		}
	}
	return validated, nil
}
