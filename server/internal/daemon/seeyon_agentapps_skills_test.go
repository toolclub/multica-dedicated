package daemon

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func appSkillTask(t *testing.T) (*Daemon, *Task, SkillData) {
	t.Helper()
	builtin := makeResolvableSkillBundle("multica-base")
	builtin.Source = "builtin"
	ref := skillRefFromBundle(builtin)
	builtin.Hash = ref.Hash
	builtin.SizeBytes = ref.SizeBytes
	for i := range builtin.Files {
		builtin.Files[i].SHA256 = ref.Files[i].SHA256
		builtin.Files[i].SizeBytes = ref.Files[i].SizeBytes
	}
	cache := NewSkillBundleCache(t.TempDir())
	const workspace = "60000000-0000-4000-8000-000000000001"
	if err := cache.Store(workspace, builtin); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.Load(workspace, ref); !ok {
		t.Fatal("builtin fixture did not produce a cache hit")
	}
	task := &Task{ID: "40000000-0000-4000-8000-000000000001", AgentID: "10000000-0000-4000-8000-000000000001", RuntimeID: "20000000-0000-4000-8000-000000000001", WorkspaceID: workspace}
	task.Agent = &AgentData{ID: task.AgentID, Name: "Figma Designer", SkillRefs: []SkillRefData{ref}}
	task.AgentAppBindings = []protocol.AgentAppTaskBinding{{PluginID: "figma", AgentID: task.AgentID, RuntimeID: task.RuntimeID, Provider: "pi", AuthorizationProvider: "claude", AccountID: "30000000-0000-4000-8000-000000000001", GrantID: "50000000-0000-4000-8000-000000000001", Revision: 1}}
	for _, name := range appcatalog.Figma().Skills {
		task.Agent.Skills = append(task.Agent.Skills, SkillData{Source: "agentapp/figma", Name: name, Description: "Bound Figma workflow", Content: "---\nname: " + name + "\ndescription: Bound Figma workflow\n---\nAPP_BODY_ANCHOR_" + name + "\nRead references/evidence.txt.", Files: []SkillFileData{{Path: "references/evidence.txt", Content: "APP_REFERENCE_ANCHOR_" + name}}})
	}
	return &Daemon{skillCache: cache}, task, builtin
}

func TestAgentAppInlineSkillsSurviveBuiltinRefResolutionAndReachPiFiles(t *testing.T) {
	d, task, builtin := appSkillTask(t)
	task.Agent.Skills = append([]SkillData{{Source: "workspace", Name: "stale-inline-copy", Content: "must not be kept when refs are authoritative"}}, task.Agent.Skills...)
	if err := d.ensureTaskSkillBundles(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if len(task.Agent.Skills) != 17 {
		t.Fatalf("resolved %d skills; want builtin plus all 16 bound Figma skills", len(task.Agent.Skills))
	}
	if task.Agent.Skills[0].ID != builtin.ID {
		t.Fatal("resolved builtin was not retained first")
	}
	var mapped []execenv.SkillContextForEnv
	for _, skill := range task.Agent.Skills {
		if skill.Name == "stale-inline-copy" {
			t.Fatal("unrelated inline skill bypassed authoritative refs")
		}
		item := execenv.SkillContextForEnv{Name: skill.Name, Description: skill.Description, Content: skill.Content}
		for _, file := range skill.Files {
			item.Files = append(item.Files, execenv.SkillFileContextForEnv{Path: file.Path, Content: file.Content})
		}
		mapped = append(mapped, item)
	}
	t.Setenv("HOME", t.TempDir())
	environment, err := execenv.Prepare(execenv.PrepareParams{WorkspacesRoot: t.TempDir(), WorkspaceID: task.WorkspaceID, WorkspaceSlug: "app-skill-regression", TaskID: task.ID, AgentName: task.Agent.Name, Provider: "pi", Task: execenv.TaskContextForEnv{AgentID: task.AgentID, AgentName: task.Agent.Name, AgentSkills: mapped}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer environment.Cleanup(true)
	for _, name := range appcatalog.Figma().Skills {
		root := filepath.Join(environment.WorkDir, ".pi", "skills", name)
		body, err := os.ReadFile(filepath.Join(root, "SKILL.md"))
		if err != nil || !strings.Contains(string(body), "APP_BODY_ANCHOR_"+name) {
			t.Fatalf("Pi skill %s was not materialized with its actual body: %v", name, err)
		}
		reference, err := os.ReadFile(filepath.Join(root, "references", "evidence.txt"))
		if err != nil || string(reference) != "APP_REFERENCE_ANCHOR_"+name {
			t.Fatalf("Pi skill %s lost its reference file: %v", name, err)
		}
	}
}

func TestAgentAppInlineSkillScopeAndManifestValidation(t *testing.T) {
	for _, name := range []string{"unbound", "wrong execution", "undeclared", "duplicate", "missing", "resolved name collision"} {
		t.Run(name, func(t *testing.T) {
			_, task, builtin := appSkillTask(t)
			switch name {
			case "unbound":
				task.AgentAppBindings = nil
			case "wrong execution":
				task.AgentAppBindings[0].RuntimeID = "different-runtime"
			case "undeclared":
				task.Agent.Skills[0].Name = "not-in-the-app-manifest"
			case "duplicate":
				task.Agent.Skills = append(task.Agent.Skills, task.Agent.Skills[0])
			case "missing":
				task.Agent.Skills = task.Agent.Skills[1:]
			case "resolved name collision":
				builtin.Name = "Figma Use"
			}
			if err := mergeSeeyonAgentAppSkills(task, []SkillData{builtin}); err == nil {
				t.Fatal("invalid application skill set was accepted")
			}
		})
	}
	t.Run("inline-only claim", func(t *testing.T) {
		d, task, builtin := appSkillTask(t)
		task.Agent.SkillRefs = nil
		task.Agent.Skills = append([]SkillData{builtin}, task.Agent.Skills...)
		if err := d.ensureTaskSkillBundles(context.Background(), task); err != nil {
			t.Fatal(err)
		}
		if len(task.Agent.Skills) != 17 {
			t.Fatalf("inline-only claim lost application skills: %d", len(task.Agent.Skills))
		}
	})
}

func TestApplicationRouterRewritesOnlyBundledGuideLinks(t *testing.T) {
	const src = "agentapp/design"
	names := []string{"paint", "layout", "icons", "motion"}
	task := Task{Agent: &AgentData{}, AgentAppBindings: []protocol.AgentAppTaskBinding{{PluginID: "design"}}}
	for _, name := range names {
		task.Agent.Skills = append(task.Agent.Skills, SkillData{Name: name, Source: src, Description: "Detailed workflow.", Content: "Read the guide."})
	}
	// Each row is the original text and its exact expected copy. Empty replacements stay verbatim.
	cases := [][2]string{
		{"---\nname: paint\ndescription: \"[example](../layout/SKILL.md)\"\n---", ""},
		{"[SKILL.md](../layout/SKILL.md#grid \"SKILL.md\")", "[SKILL.md](../layout/guide.md#grid \"SKILL.md\")"},
		{"[self](<./SKILL.md?version=SKILL.md#start>)", "[self](<./guide.md?version=SKILL.md#start>)"},
		{"[use][ref]\n\n[ref]: ../icons/SKILL.md \"Read SKILL.md\"", "[use][ref]\n\n[ref]: ../icons/guide.md \"Read SKILL.md\""},
		{"Use SKILL.md, `[example](../layout/SKILL.md)` and `$layout`.", ""},
		{"```markdown\n[example](../layout/SKILL.md)\n```", ""},
		{"[external](https://example.com/motion/SKILL.md) [missing](../unknown/SKILL.md) [root](/icons/SKILL.md) [directory](SKILL.md/) [other](NOT-SKILL.md)", ""},
	}
	var before, after []string
	for _, c := range cases {
		before = append(before, c[0])
		want := c[1]
		if want == "" {
			want = c[0]
		}
		after = append(after, want)
	}
	task.Agent.Skills[0].Content = strings.Join(before, "\n\n")
	task.Agent.Skills[0].Files = []SkillFileData{{Path: "examples/usage.md", Content: "[paint](../SKILL.md) [layout](../../layout/SKILL.md)"}, {Path: "sample.txt", Content: "[paint](../SKILL.md)"}}
	routed := routeApplicationSkills(task)
	if len(routed) != 1 {
		t.Fatalf("got %d discovery entries", len(routed))
	}
	router := routed[0]
	for _, name := range names {
		if !strings.Contains(router.Description, name) || !strings.Contains(router.Content, "["+name+"](references/"+name+"/guide.md)") {
			t.Errorf("missing router mapping for %s", name)
		}
	}
	expected := map[string]string{"references/paint/guide.md": strings.Join(after, "\n\n"), "references/paint/examples/usage.md": "[paint](../guide.md) [layout](../../layout/guide.md)", "references/paint/sample.txt": "[paint](../SKILL.md)"}
	for _, file := range router.Files {
		if want, ok := expected[file.Path]; ok {
			if file.Content != want {
				t.Errorf("%s:\n%s\nwant:\n%s", file.Path, file.Content, want)
			}
			delete(expected, file.Path)
		}
	}
	if len(expected) != 0 {
		t.Fatal("missing routed files", expected)
	}
}

func TestApplicationRouterWithoutAgent(t *testing.T) {
	if got := routeApplicationSkills(Task{}); len(got) != 0 {
		t.Fatalf("unexpected skills %v", got)
	}
}
