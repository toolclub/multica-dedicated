package execenv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPiManagedSkillsUseWorkspaceComposeAliasAndCleanupPhysicalFiles(t *testing.T) {
	workDir := t.TempDir()
	canonical := filepath.Join(workDir, ".agents", "skills")
	if err := os.MkdirAll(canonical, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workDir, ".pi"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(workDir, ".pi", "skills")
	if err := os.Symlink(filepath.Join("..", ".agents", "skills"), alias); err != nil {
		t.Skip(err)
	}
	userFile := filepath.Join(canonical, "user.txt")
	if err := os.WriteFile(userFile, []byte("existing workspace content"), 0600); err != nil {
		t.Fatal(err)
	}
	env, err := Prepare(PrepareParams{WorkspacesRoot: t.TempDir(), WorkspaceID: "alias-workspace", TaskID: "b1f43309-9ae9-4ea1-836b-b921fdd2d633", Provider: "pi", LocalWorkDir: workDir, Task: TaskContextForEnv{AgentSkills: []SkillContextForEnv{{Name: "Proof", Description: "Verify alias delivery", Content: "Read the supplied evidence."}}}}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(canonical, "proof", "SKILL.md")
	if !reflect.DeepEqual(env.PiSkillPaths, []string{want}) {
		t.Fatalf("physical managed paths = %v", env.PiSkillPaths)
	}
	if err := CleanupSidecars(env.RootDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Cleanup(true) })
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Fatalf("task skill was retained: %v", err)
	}
	if info, err := os.Lstat(alias); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("workspace alias changed")
	}
	if data, err := os.ReadFile(userFile); err != nil || string(data) != "existing workspace content" {
		t.Fatal("workspace content changed")
	}
}

func TestPiManagedSkillsOnlyTrustWrittenPrimaryFiles(t *testing.T) {
	workDir := t.TempDir()
	userDir := filepath.Join(workDir, ".pi", "skills", "review")
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(userDir, "SKILL.md")
	if err := os.WriteFile(userFile, []byte("user-owned skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(workDir, ".pi", "skills", "unknown", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(unknown), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unknown, []byte("unknown project skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	environment, err := Prepare(PrepareParams{
		WorkspacesRoot: t.TempDir(), WorkspaceID: "ws-pi-managed", TaskID: "bbf11b65-645d-43c7-b1c4-cbc78ca9f181", Provider: "pi", LocalWorkDir: workDir,
		Task: TaskContextForEnv{AgentSkills: []SkillContextForEnv{
			{Name: "Review", Description: "Review the assigned work", Content: "Review safely.", Files: []SkillFileContextForEnv{{Path: "references/SKILL.md", Content: "A supporting file is not another skill."}}},
			{Name: "Manual", Description: "Run only on explicit request", Content: "---\nname: manual\ndescription: Run only on explicit request\ndisable-model-invocation: true\n---\nManual instructions."},
		}, DisabledRuntimeSkills: []RuntimeSkillRefForEnv{{Root: "provider", Key: "review", Name: "Review"}}},
	}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer environment.Cleanup(false)
	want := []string{filepath.Join(workDir, ".pi", "skills", "review-multica", "SKILL.md"), filepath.Join(workDir, ".pi", "skills", "manual", "SKILL.md")}
	if !reflect.DeepEqual(environment.PiSkillPaths, want) {
		t.Fatalf("wrong explicitly loaded files: got %v want %v", environment.PiSkillPaths, want)
	}
	manifestRaw, err := os.ReadFile(filepath.Join(environment.RootDir, sidecarManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	var manifest sidecarManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, path := range environment.PiSkillPaths {
		found := false
		for _, written := range manifest.Files {
			if written == path {
				found = true
			}
		}
		if !found {
			t.Errorf("explicit file lacks write provenance: %s", path)
		}
	}
	bytes, err := os.ReadFile(userFile)
	if err != nil || string(bytes) != "user-owned skill" {
		t.Fatal("user skill was modified")
	}
	manual, err := os.ReadFile(want[1])
	if err != nil || !strings.Contains(string(manual), "disable-model-invocation: true") {
		t.Fatal("manual invocation policy was lost")
	}
	encoded, err := json.Marshal(environment)
	if err != nil {
		t.Fatal(err)
	}
	var restored Environment
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored.PiSkillPaths, want) {
		t.Fatal("isolated preparation lost managed paths")
	}
}

func TestPiManagedSkillsRefreshOnReuseAndRemoval(t *testing.T) {
	first, err := Prepare(PrepareParams{
		WorkspacesRoot: t.TempDir(), WorkspaceID: "ws-pi-reuse", TaskID: "76a5f453-b96c-429a-8409-d8be20d24190", Provider: "pi",
		Task: TaskContextForEnv{AgentSkills: []SkillContextForEnv{{Name: "Old", Description: "Old assignment", Content: "Old"}, {Name: "Keep", Description: "Keep assignment", Content: "Before"}}},
	}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Cleanup(true)
	unknown := filepath.Join(first.WorkDir, ".pi", "skills", "user-extra", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(unknown), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unknown, []byte("user extra"), 0o600); err != nil {
		t.Fatal(err)
	}
	refreshed := Reuse(ReuseParams{WorkDir: first.WorkDir, Provider: "pi", Task: TaskContextForEnv{AgentSkills: []SkillContextForEnv{{Name: "Keep", Description: "Keep assignment", Content: "After"}}}}, testLogger())
	if refreshed == nil {
		t.Fatal("could not reuse the skill environment")
	}
	want := []string{filepath.Join(first.WorkDir, ".pi", "skills", "keep", "SKILL.md")}
	if !reflect.DeepEqual(refreshed.PiSkillPaths, want) {
		t.Fatalf("reuse retained stale paths: %v", refreshed.PiSkillPaths)
	}
	if _, err := os.Stat(filepath.Join(first.WorkDir, ".pi", "skills", "old", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("removed assignment remains")
	}
	removed := Reuse(ReuseParams{WorkDir: first.WorkDir, Provider: "pi"}, testLogger())
	if removed == nil || len(removed.PiSkillPaths) != 0 {
		t.Fatal("disabled/removed assignments remain explicitly loaded")
	}
	if _, err := os.Stat(unknown); err != nil {
		t.Fatal("user-owned extra skill was removed")
	}
}

func TestPiManagedSkillsRejectChangedLinks(t *testing.T) {
	workDir := t.TempDir()
	manifest := &sidecarManifest{}
	if _, err := writeContextFiles(workDir, "pi", TaskContextForEnv{AgentSkills: []SkillContextForEnv{{Name: "Probe", Description: "Probe", Content: "Managed"}}}, manifest); err != nil {
		t.Fatal(err)
	}
	primary := filepath.Join(workDir, ".pi", "skills", "probe", "SKILL.md")
	if err := os.Remove(primary); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(outside, []byte("unknown"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, primary); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := piManagedSkillPaths(workDir, "pi", manifest); err == nil {
		t.Fatal("trusted a replaced symbolic-link skill")
	}
}

func TestPiManagedSkillsRejectChangedWorkspaceAlias(t *testing.T) {
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, ".agents", "skills"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workDir, ".pi"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(workDir, ".pi", "skills")
	if err := os.Symlink(filepath.Join("..", ".agents", "skills"), alias); err != nil {
		t.Skip(err)
	}
	manifest := &sidecarManifest{}
	if _, err := writeContextFiles(workDir, "pi", TaskContextForEnv{AgentSkills: []SkillContextForEnv{{Name: "Probe", Description: "Probe", Content: "Owned task content"}}}, manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), alias); err != nil {
		t.Fatal(err)
	}
	if _, err := piManagedSkillPaths(workDir, "pi", manifest); err == nil {
		t.Fatal("changed alias silently bypassed managed skill validation")
	}
}
