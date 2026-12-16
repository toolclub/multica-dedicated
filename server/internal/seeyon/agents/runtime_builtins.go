package agents

import (
	"path"

	"github.com/multica-ai/multica/server/internal/service"
)

// RuntimeBuiltinSkill is a content-only baseline from server-embedded skills.
// It carries no employee skill content, filesystem paths, or runtime identity.
type RuntimeBuiltinSkill struct {
	Source string            `json:"source"`
	Name   string            `json:"name"`
	Files  map[string]string `json:"files"`
}

// RuntimeBuiltinSkills must be called with the host's embedded builtin catalog,
// never with user-submitted skill metadata. Invalid groups remain unrecognized
// so the worker preserves the candidate for ordinary preview review.
func RuntimeBuiltinSkills(skills []service.AgentSkillData) []RuntimeBuiltinSkill {
	result := []RuntimeBuiltinSkill{}
	for _, skill := range skills {
		if !skillName.MatchString(skill.Name) || (skill.ID != "" && skill.ID != service.BuiltinSkillID(skill.Name)) || (skill.Source != "" && skill.Source != "builtin") {
			continue
		}
		files := map[string]string{"SKILL.md": Digest([]byte(skill.Content))}
		valid := true
		for _, file := range skill.Files {
			if file.Path != path.Clean(file.Path) || !AllowedPath("skills/"+skill.Name+"/"+file.Path) {
				valid = false
				break
			}
			hash := Digest([]byte(file.Content))
			if previous, exists := files[file.Path]; exists && previous != hash {
				valid = false
				break
			}
			files[file.Path] = hash
		}
		if valid && len(files) <= MaxFiles {
			result = append(result, RuntimeBuiltinSkill{Source: "builtin", Name: skill.Name, Files: files})
		}
	}
	return result
}
