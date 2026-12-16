package agentapps

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/skill"
)

var skillNonAlphaNum = regexp.MustCompile(`[^a-z0-9]+`)

// SkillSlug compares the names used for an application's task-local skills.
func SkillSlug(name string) string {
	return strings.Trim(skillNonAlphaNum.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-"), "-")
}

type SkillFile struct {
	Path    string `json:"path"`
	Content string `json:"-"`
}

type Skill struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Content     string      `json:"-"`
	Files       []SkillFile `json:"files"`
}

// LoadSkillResources reads the selected, pinned checkout's skills/ directory.
// Resources remain local and never become workspace-wide skill rows.
func LoadSkillResources(directory string) ([]Skill, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return loadSkillFS(root.FS())
}

func loadSkillFS(root fs.FS) ([]Skill, error) {
	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		return nil, err
	}
	var skills []Skill
	var total int64
	var files int
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, errors.New("skill root contains a symbolic link")
		}
		if !entry.IsDir() {
			continue
		}
		var loaded Skill
		loaded.Name = entry.Name()
		err := fs.WalkDir(root, entry.Name(), func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return errors.New("skill resource contains a symbolic link")
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				return errors.New("skill resource is not a regular file")
			}
			files++
			if files > 1024 {
				return errors.New("too many skill resources")
			}
			file, err := root.Open(name)
			if err != nil {
				return err
			}
			raw, readErr := io.ReadAll(io.LimitReader(file, 4<<20+1))
			_ = file.Close()
			total += int64(len(raw))
			if readErr != nil {
				return readErr
			}
			if len(raw) > 4<<20 || total > 32<<20 || !utf8.Valid(raw) {
				return errors.New("skill resource exceeds text limits")
			}
			relative := strings.TrimPrefix(name, loaded.Name+"/")
			if relative == "SKILL.md" {
				loaded.Content = string(raw)
				_, loaded.Description = skill.ParseSkillFrontmatter(loaded.Content)
			} else {
				loaded.Files = append(loaded.Files, SkillFile{Path: path.Clean(relative), Content: string(raw)})
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("load skill %s: %w", loaded.Name, err)
		}
		if loaded.Content == "" || strings.TrimSpace(loaded.Description) == "" {
			return nil, fmt.Errorf("skill %s is missing its body or description", loaded.Name)
		}
		skills = append(skills, loaded)
	}
	if len(skills) == 0 {
		return nil, errors.New("no skill resources found")
	}
	return skills, nil
}
