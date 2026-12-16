package workspaceskills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPiDirectoryResolvesOnlyTheCanonicalWorkspaceAlias(t *testing.T) {
	for _, scenario := range []string{"canonical", "outside", "other workspace directory", "linked canonical"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			canonical := filepath.Join(root, ".agents", "skills")
			if err := os.MkdirAll(canonical, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, ".pi"), 0700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join("..", ".agents", "skills")
			switch scenario {
			case "outside":
				target = t.TempDir()
			case "other workspace directory":
				target = filepath.Join("..", "other")
			case "linked canonical":
				if err := os.Remove(canonical); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), canonical); err != nil {
					t.Skip(err)
				}
			}
			if err := os.Symlink(target, filepath.Join(root, ".pi", "skills")); err != nil {
				t.Skip(err)
			}
			got, err := PiDirectory(root)
			if scenario == "canonical" {
				if err != nil || got != canonical {
					t.Fatalf("canonical alias = %q, %v", got, err)
				}
			} else if err == nil {
				t.Fatal("accepted an untrusted alias")
			}
		})
	}
}
