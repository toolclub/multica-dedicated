package agents

import (
	"context"
	"encoding/json"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"strings"
	"testing"
)

func TestRelatedFieldDefinitionRequiresSameVerifiedSourceAndScope(t *testing.T) {
	base := Memory{ID: NewID(), AgentID: NewID(), Scope: "agent", SourceType: "upload", Kind: "experience", LoadMode: "on_demand", Status: "active", ProjectID: "scope-A", TaskType: "chat", SourcePath: "ops/routes.md", sourceAnchor: recallAnchor{Source: "release", Section: strings.Repeat("a", 64)}}
	seed := base
	seed.SourceEvidence = "The route template is /<DEVICE_TAG>/<STAGE_KEY>."
	def := base
	def.ID = NewID()
	def.Title = "Where to find <DEVICE_TAG>"
	def.SourceEvidence = "Read <DEVICE_TAG> from the approved device panel."
	match := func(seed, def Memory, other ...Memory) map[string]bool {
		items := map[string]recallUpload{seed.ID: {group: seed.ID, source: &seed}, def.ID: {group: def.ID, source: &def}}
		for i := range other {
			m := &other[i]
			items[m.ID] = recallUpload{group: m.ID, source: m}
		}
		return relatedFieldDefinitions([]string{seed.ID}, items)
	}
	if !match(seed, def)[def.ID] {
		t.Fatal("same-section template lost its documented field definition")
	}
	for _, alter := range []func(*Memory){
		func(m *Memory) { m.AgentID = NewID() }, func(m *Memory) { m.ProjectID = "" }, func(m *Memory) { m.TaskType = "issue" },
		func(m *Memory) { m.SourcePath = "different/routes.md" }, func(m *Memory) { m.sourceAnchor.Source = "different release" }, func(m *Memory) { m.sourceAnchor.Section = strings.Repeat("b", 64) },
		func(m *Memory) { m.sourceAnchor.Ambiguous = true }, func(m *Memory) { m.sourceAnchor.InlineScope = true }, func(m *Memory) { m.sourceAnchor.AuthorID = true; m.sourceAnchor.Key = "other-rule" }, func(m *Memory) { m.sourceAnchor.Section = "" }, func(m *Memory) { m.ManuallyEdited = true }, func(m *Memory) { m.Status = "pending" }, func(m *Memory) { m.Scope = "listing" },
	} {
		invalid := def
		alter(&invalid)
		if match(seed, invalid)[def.ID] {
			t.Fatal("definition escaped its authorized, attested scope")
		}
		invalid = seed
		alter(&invalid)
		if match(invalid, def)[def.ID] {
			t.Fatal("stale or foreign seed established a source relationship")
		}
	}
	rival := def
	rival.ID = NewID()
	rival.SourceEvidence = "Read <DEVICE_TAG> from the records desk."
	if got := match(seed, def, rival); got[def.ID] || got[rival.ID] {
		t.Fatal("multiple incompatible sources resolved to one field definition")
	}
	unrelated := def
	unrelated.SourceEvidence = "A template uses <DEVICE_TAG>; read <OTHER_TAG> from the records desk."
	if match(seed, unrelated)[def.ID] {
		t.Fatal("a second field's definition justified the first")
	}
}

func TestUploadedFieldAnchorIsLoadedOnlyForServerRecall(t *testing.T) {
	f := mergeFixture(t)
	const quote = "Read <DEPOT_TAG> from the dispatch terminal before creating the label."
	j := f.revision(t, "# Loading dock\n"+quote, rule(quote))
	if j.Status != "completed" {
		t.Fatal(j.ErrorCode)
	}
	q := db.New(f.h.Store.Pool)
	scope, err := resolveMemoryScope(context.Background(), q, f.a, "", f.agent)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := listMemoryScope(context.Background(), q, f.a, scope)
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	m := rows[0]
	if _, ok := provenSection(&m); !ok || len(m.sourceAnchor.Section) != 64 {
		t.Fatal("missing server-verified section after reload")
	}
	body, _ := json.Marshal(m)
	if strings.Contains(string(body), m.sourceAnchor.Section) || strings.Contains(string(body), "upload_anchor") {
		t.Fatal("source anchor leaked into the public notebook schema")
	}
}
