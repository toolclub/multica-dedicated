package agents

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/multica-ai/multica/server/internal/seeyon/privatescan"
	"github.com/multica-ai/multica/server/internal/service"
	"gopkg.in/yaml.v3"
)

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func platformSkillDirectory(id, name string) string {
	label := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(label) > 16 {
		label = strings.TrimRight(label[:16], "-")
	}
	if label == "" {
		label = "skill"
	}
	return "multica-" + label + "-" + strings.ToLower(id)
}

// PortablePlatformSkills snapshots explicit Agent skill bindings, including
// their supporting files. A namespaced slug avoids replacing the common base.
func PortablePlatformSkills(skills []service.AgentSkillData) ([]File, string, error) {
	files := []File{}
	var guidance strings.Builder
	total := 0
	for _, s := range skills {
		if !validID(s.ID) {
			return nil, "", problem(409, "source_skill_invalid")
		}
		slug := platformSkillDirectory(s.ID, s.Name)
		text := strings.ReplaceAll(s.Content, "\r\n", "\n")
		header := map[string]any{}
		body := text
		if match := frontmatter.FindStringSubmatchIndex(text); match != nil {
			if yaml.Unmarshal([]byte(text[match[2]:match[3]]), &header) != nil {
				return nil, "", problem(409, "source_skill_invalid")
			}
			body = text[match[1]:]
		} else if strings.HasPrefix(text, "---\n") {
			return nil, "", problem(409, "source_skill_invalid")
		}
		header["name"] = slug
		if description, ok := header["description"].(string); !ok || strings.TrimSpace(description) == "" {
			header["description"] = s.Description
			if s.Description == "" {
				header["description"] = "Imported Multica skill: " + s.Name
			}
		}
		meta, err := yaml.Marshal(header)
		if err != nil {
			return nil, "", problem(409, "source_skill_invalid")
		}
		entry := "---\n" + string(meta) + "---\n" + body
		local := []service.AgentSkillFileData{{Path: "SKILL.md", Content: entry}}
		for _, file := range s.Files {
			if file.Path == "SKILL.md" {
				if strings.ReplaceAll(file.Content, "\r\n", "\n") != text {
					return nil, "", problem(409, "source_skill_entry_conflict")
				}
				continue
			}
			local = append(local, file)
		}
		for _, f := range local {
			name := "skills/" + slug + "/" + f.Path
			if !AllowedPath(name) || len(f.Content) > MaxFileBytes || privatescan.ScanPackageText(name, f.Content) != "" {
				return nil, "", problem(409, "source_skill_requires_review")
			}
			total += len(f.Content)
			if total > MaxPackageBytes || len(files) >= MaxFiles {
				return nil, "", problem(409, "source_skills_too_large")
			}
			files = append(files, File{Path: name, Content: f.Content, SHA256: Digest([]byte(f.Content))})
		}
		quoted, _ := json.Marshal(s.Name)
		fmt.Fprintf(&guidance, "\n- Source Multica skill %s is installed at `.agents/skills/%s/SKILL.md`; read it when the task calls for that capability.", quoted, slug)
	}
	return files, guidance.String(), nil
}
