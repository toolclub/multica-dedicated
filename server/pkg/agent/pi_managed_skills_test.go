package agent

import (
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPiExplicitManagedSkillArgsPreserveProjectTrust(t *testing.T) {
	root := t.TempDir()
	var files []string
	for _, name := range []string{"review with spaces", "manual"} {
		path := filepath.Join(root, name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("Managed"), 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
	}
	validated, err := validatePiManagedSkillPaths(append(files, files[0]))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(validated, files) {
		t.Fatal("managed file list was not deduplicated")
	}
	args := buildPiArgs("", ExecOptions{PiSkillPaths: validated}, slog.Default())
	var loaded []string
	for i, arg := range args {
		if arg == "--approve" || arg == "-a" {
			t.Fatal("managed skills granted project-wide trust")
		}
		if arg == "--skill" {
			loaded = append(loaded, args[i+1])
		}
	}
	if !reflect.DeepEqual(loaded, files) {
		t.Fatalf("wrong explicit skill arguments: %v", args)
	}
}

func TestPiManagedSkillArgumentsRejectDirectoriesAndLinks(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{root, filepath.Join(root, "missing", "SKILL.md"), "relative/SKILL.md"} {
		if _, err := validatePiManagedSkillPaths([]string{path}); err == nil {
			t.Errorf("accepted untrusted managed path %s", path)
		}
	}
	file := filepath.Join(root, "SKILL.md")
	if err := os.WriteFile(file, []byte("Managed"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, link); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := validatePiManagedSkillPaths([]string{link}); err == nil {
		t.Fatal("accepted a linked managed file")
	}
}
