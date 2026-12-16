package agentapps

import (
	"context"
	"embed"
	"errors"
	"io/fs"

	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
)

// Bundles are version-pinned at build time; task claim never requires Internet access.
//
//go:embed resources/*/*/skills
var bundledSkills embed.FS

type ResourceBundle struct{ Registry *appcatalog.Registry }

func (b *ResourceBundle) Load(ctx context.Context, appID string) ([]Skill, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, ok := b.Registry.Lookup(appID)
	if !ok {
		return nil, problem(404, "app_not_found")
	}
	if len(d.Skills) == 0 {
		return []Skill{}, nil
	}
	source, err := fs.Sub(bundledSkills, "resources/"+d.ID+"/"+d.Revision+"/skills")
	if err != nil {
		return nil, problem(503, "skills_unavailable")
	}
	skills, err := loadSkillFS(source)
	if err != nil {
		return nil, problem(503, "skills_unavailable")
	}
	if err = validateSkillManifest(d, skills); err != nil {
		return nil, problem(503, "skills_unavailable")
	}
	return skills, nil
}

func validateSkillManifest(d appcatalog.Definition, skills []Skill) error {
	if len(d.Skills) != len(skills) {
		return errors.New("resource manifest does not match code catalog")
	}
	expected := map[string]bool{}
	for _, name := range d.Skills {
		expected[name] = true
	}
	for _, skill := range skills {
		if !expected[skill.Name] {
			return errors.New("undeclared or duplicate skill resource")
		}
		delete(expected, skill.Name)
	}
	if len(expected) != 0 {
		return errors.New("declared skill resource missing")
	}
	return nil
}
