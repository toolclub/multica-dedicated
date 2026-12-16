package agentapps

import (
	"context"
	"testing"

	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
)

func TestBundledApplicationResources(t *testing.T) {
	b := ResourceBundle{Registry: appcatalog.DefaultRegistry()}
	for _, d := range b.Registry.List() {
		skills, err := b.Load(context.Background(), d.ID)
		if err != nil || len(skills) != len(d.Skills) {
			t.Fatalf("%s: %d skills, %v", d.ID, len(skills), err)
		}
	}
}
func TestApplicationWithoutSkillsNeedsNoSource(t *testing.T) {
	b := ResourceBundle{Registry: appcatalog.NewRegistry(appcatalog.Definition{ID: "tools-only"})}
	skills, err := b.Load(context.Background(), "tools-only")
	if err != nil || len(skills) != 0 {
		t.Fatalf("%v %v", skills, err)
	}
}
func TestMissingPinnedBundleFailsExplicitly(t *testing.T) {
	d := appcatalog.Figma()
	d.Revision = "missing"
	b := ResourceBundle{Registry: appcatalog.NewRegistry(d)}
	if _, err := b.Load(context.Background(), d.ID); err == nil || err.Error() != "skills_unavailable" {
		t.Fatal(err)
	}
}
