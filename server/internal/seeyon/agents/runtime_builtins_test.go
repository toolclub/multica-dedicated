package agents

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestRuntimeBuiltinBaselinesUseCompleteEmbeddedCatalog(t *testing.T) {
	var tasks service.TaskService
	catalog := tasks.AllBuiltinSkills()
	baselines := RuntimeBuiltinSkills(catalog)
	var platform *RuntimeBuiltinSkill
	for i := range baselines {
		if baselines[i].Name == service.PlatformSkillName {
			platform = &baselines[i]
		}
	}
	if platform == nil || platform.Source != "builtin" {
		t.Fatal("platform baseline missing")
	}
	for _, file := range []string{"SKILL.md", "references/issues.md", "references/docs.md", "references/environments.md"} {
		if platform.Files[file] == "" {
			t.Fatalf("platform baseline missing %s", file)
		}
	}
	for _, builtin := range catalog {
		if builtin.Name != service.PlatformSkillName {
			continue
		}
		want := map[string]string{"SKILL.md": Digest([]byte(builtin.Content))}
		for _, file := range builtin.Files {
			want[file.Path] = Digest([]byte(file.Content))
		}
		if !maps.Equal(platform.Files, want) {
			t.Fatalf("platform digests differ from embedded files: got %d, want %d", len(platform.Files), len(want))
		}
	}
	personal := service.AgentSkillData{ID: NewID(), Name: "multica-personal", Content: "personal"}
	if len(RuntimeBuiltinSkills([]service.AgentSkillData{personal})) != 0 {
		t.Fatal("workspace skill identity became a runtime baseline")
	}
}

func TestRuntimeBuiltinBaselinesAreTaskPayloadOnly(t *testing.T) {
	s, _, h := testService(t)
	s.RuntimeBuiltins = []RuntimeBuiltinSkill{{Source: "builtin", Name: "multica-platform", Files: map[string]string{"SKILL.md": Digest([]byte("builtin"))}}}
	input := selectionFixture()
	input.SourceID = NewID()
	w := callAPI(t, s, "POST", "/prepare", input)
	requireCode(t, w, 201)
	var op Operation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil {
		t.Fatal(err)
	}
	actWorker(h, op)
	w = callAPI(t, s, "GET", "/operations/"+op.ID+"/payload", nil)
	requireCode(t, w, 200)
	var payload struct {
		Builtins []RuntimeBuiltinSkill `json:"runtime_builtin_skills"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil || len(payload.Builtins) != 1 || payload.Builtins[0].Files["SKILL.md"] != s.RuntimeBuiltins[0].Files["SKILL.md"] {
		t.Fatal("trusted runtime baseline missing from task payload", err)
	}
	h.actor = Actor{UserID: testUser, WorkspaceID: testWorkspace, Human: true}
	w = callAPI(t, s, "GET", "/operations/"+op.ID, nil)
	requireCode(t, w, 200)
	var detail map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if _, exists := detail["runtime_builtin_skills"]; exists {
		t.Fatal("runtime baseline leaked into owner operation persistence")
	}
}
