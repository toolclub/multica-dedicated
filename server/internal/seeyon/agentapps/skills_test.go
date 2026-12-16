package agentapps

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFigmaSkillResourcesStayTogether(t *testing.T) {
	directory := t.TempDir()
	if err := os.MkdirAll(filepath.Join(directory, "figma-use", "references"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"figma-use/SKILL.md":          "---\nname: figma-use\ndescription: Inspect Figma files.\n---\nRead references/api.md before using the tool.",
		"figma-use/references/api.md": "API details",
	} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	skills, err := LoadSkillResources(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 1 || skills[0].Name != "figma-use" || len(skills[0].Files) != 1 || skills[0].Files[0].Path != "references/api.md" {
		t.Fatalf("incomplete skill resources: %#v", skills)
	}
}

func TestFigmaSkillsRejectEscapingLinks(t *testing.T) {
	directory := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(directory, "figma-use")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSkillResources(directory); err == nil {
		t.Fatal("accepted linked skill directory")
	}
}
