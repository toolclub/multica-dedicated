package execenv

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendTaskSkillsDelaysApplicationsAndPreservesOrdinarySkills(t *testing.T) {
	for _, provider := range []string{"claude", "opencode", "pi", "codex", "codebuddy", "dsh", "hermes", "qwenpaw"} {
		t.Run(provider, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("CODEX_HOME", t.TempDir())
			root := t.TempDir()
			work := filepath.Join(root, "work")
			if err := os.Mkdir(work, 0700); err != nil {
				t.Fatal(err)
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			env := &Environment{RootDir: root, WorkDir: work, CodexHome: filepath.Join(root, "codex"), HermesHome: filepath.Join(root, "hermes"), QwenpawWorkspace: filepath.Join(root, "qwenpaw")}
			ordinary := SkillContextForEnv{Name: "ordinary", Description: "Normal skill", Content: "Normal skill"}
			allowed := SkillContextForEnv{Name: "docs-use", Description: "Available application", Content: "Read documents"}
			initial := TaskContextForEnv{AgentSkills: []SkillContextForEnv{ordinary}}
			manifest := &sidecarManifest{}
			if _, err := writeContextFiles(work, provider, initial, manifest); err != nil {
				t.Fatal(err)
			}
			if err := writeSidecarManifest(root, manifest); err != nil {
				t.Fatal(err)
			}
			if provider == "codex" {
				if err := os.MkdirAll(env.CodexHome, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(env.CodexHome, ".credentials.json"), []byte("retained credential marker"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			full := TaskContextForEnv{AgentSkills: []SkillContextForEnv{ordinary, allowed}}
			if err := AppendTaskSkills(env, provider, full, []SkillContextForEnv{allowed}, logger); err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.Name() == "SKILL.md" {
					raw, e := os.ReadFile(path)
					if e != nil {
						return e
					}
					if strings.Contains(string(raw), "Normal skill") {
						seen["ordinary"] = true
					}
					if strings.Contains(string(raw), "Read documents") {
						seen["docs"] = true
					}
					if strings.Contains(string(raw), "figma") {
						t.Fatal("omitted application materialized")
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if !seen["ordinary"] || !seen["docs"] {
				t.Fatalf("missing task skills: %v", seen)
			}
			if provider == "pi" && len(env.PiSkillPaths) != 2 {
				t.Fatalf("Pi paths not updated: %v", env.PiSkillPaths)
			}
			if provider == "codex" {
				raw, err := os.ReadFile(filepath.Join(env.CodexHome, ".credentials.json"))
				if err != nil || string(raw) != "retained credential marker" {
					t.Fatal("skill hydration modified credentials")
				}
			}
		})
	}
}
