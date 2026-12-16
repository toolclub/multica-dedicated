package execenv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/internal/seeyon/workspaceskills"
)

// piManagedSkillPaths trusts only primary files in this preparation's write
// manifest. Scanning the directory would also approve user-owned project skills.
func piManagedSkillPaths(workDir, provider string, manifest *sidecarManifest) ([]string, error) {
	if provider != "pi" || manifest == nil {
		return nil, nil
	}
	workDir, err := filepath.Abs(workDir)
	if err != nil {
		return nil, err
	}
	// seeyon: reject changed workspace aliases before selecting trusted files.
	parent, err := workspaceskills.PiDirectory(workDir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var paths []string
	seen := make(map[string]bool)
	for _, written := range manifest.Files {
		absolute, err := filepath.Abs(written)
		if err != nil {
			return nil, err
		}
		relative, err := filepath.Rel(parent, absolute)
		if err != nil || !filepath.IsLocal(relative) {
			continue
		}
		parts := strings.Split(filepath.ToSlash(relative), "/")
		if len(parts) != 2 || parts[1] != "SKILL.md" {
			continue
		}
		inside, err := filepath.Rel(workDir, absolute)
		if err != nil || !filepath.IsLocal(inside) {
			return nil, fmt.Errorf("managed Pi skill escapes the task workdir")
		}
		components := strings.Split(filepath.ToSlash(inside), "/")
		for i := range components {
			info, err := root.Lstat(filepath.FromSlash(strings.Join(components[:i+1], "/")))
			if err != nil {
				return nil, fmt.Errorf("inspect managed Pi skill: %w", err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("managed Pi skill path contains a symbolic link")
			}
			if i == len(components)-1 && !info.Mode().IsRegular() {
				return nil, fmt.Errorf("managed Pi skill is not a regular file")
			}
		}
		if !seen[absolute] {
			seen[absolute] = true
			paths = append(paths, absolute)
		}
	}
	return paths, nil
}
