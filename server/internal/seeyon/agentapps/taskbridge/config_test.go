package taskbridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testCapability = "/ABCDEF0123456789abcdef012345"

var testIdentity = Identity{TaskID: "task", AgentID: "agent", WorkspaceID: "workspace"}

func taskEnvironment(t *testing.T, root string) {
	t.Helper()
	for key, value := range map[string]string{"MULTICA_TASK_CONFIG_ROOT": root, "MULTICA_TASK_ID": testIdentity.TaskID, "MULTICA_AGENT_ID": testIdentity.AgentID, "MULTICA_WORKSPACE_ID": testIdentity.WorkspaceID} {
		t.Setenv(key, value)
	}
}
func TestTaskConfigIdentityAndGenerationCleanup(t *testing.T) {
	root := t.TempDir()
	taskEnvironment(t, root)
	first, err := Write(root, testIdentity, map[string]string{"z-app": "http://127.0.0.1:12345" + testCapability, "figma": "http://[::1]:23456" + testCapability})
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	config, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(config.AppIDs(), ","); got != "figma,z-app" {
		t.Fatalf("unexpected IDs: %s", got)
	}
	info, err := os.Stat(filepath.Join(root, configName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("task config must be private")
	}
	second, err := Write(root, testIdentity, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	first()
	config, err = Load()
	if err != nil || len(config.AppIDs()) != 0 {
		t.Fatal("previous cleanup deleted the current generation")
	}
	second()
	second()
	if _, err := Load(); err == nil {
		t.Fatal("removed configuration remained usable")
	}
}
func TestTaskConfigRefusesMissingOrDifferentIdentity(t *testing.T) {
	for _, key := range []string{"MULTICA_TASK_ID", "MULTICA_AGENT_ID", "MULTICA_WORKSPACE_ID", "MULTICA_TASK_CONFIG_ROOT"} {
		t.Run(key, func(t *testing.T) {
			root := t.TempDir()
			taskEnvironment(t, root)
			cleanup, err := Write(root, testIdentity, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			t.Setenv(key, "")
			if _, err := Load(); err == nil {
				t.Fatal("missing task context was accepted")
			}
		})
	}
	for _, key := range []string{"MULTICA_TASK_ID", "MULTICA_AGENT_ID", "MULTICA_WORKSPACE_ID"} {
		t.Run("mismatched "+key, func(t *testing.T) {
			root := t.TempDir()
			taskEnvironment(t, root)
			cleanup, err := Write(root, testIdentity, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			t.Setenv(key, "different")
			if _, err := Load(); err == nil {
				t.Fatal("foreign task configuration was accepted")
			}
		})
	}
}
func TestTaskConfigRejectsSSRFEndpointsOnWriteAndLoad(t *testing.T) {
	for _, endpoint := range []string{
		"http://localhost:1234" + testCapability, "http://127.0.0.2:1234" + testCapability, "http://169.254.169.254:80" + testCapability,
		"https://127.0.0.1:1234" + testCapability, "http://127.0.0.1" + testCapability, "http://127.0.0.1:0" + testCapability, "http://127.0.0.1:65536" + testCapability,
		"http://user:secret@127.0.0.1:1234" + testCapability, "http://127.0.0.1:1234" + testCapability + "?secret=x", "http://127.0.0.1:1234" + testCapability + "?",
		"http://127.0.0.1:1234" + testCapability + "#fragment", "http://127.0.0.1:1234/", "http://127.0.0.1:1234/short", "http://127.0.0.1:1234/parent/" + testCapability,
		"http://127.0.0.1:1234/%41BCDEF0123456789abcdef012345", "http://127.0.0.1.evil.test:1234" + testCapability,
	} {
		t.Run(endpoint, func(t *testing.T) {
			root := t.TempDir()
			taskEnvironment(t, root)
			if cleanup, err := Write(root, testIdentity, map[string]string{"figma": endpoint}); err == nil {
				cleanup()
				t.Fatal("unsafe endpoint was written")
			}
			raw, _ := json.Marshal(diskConfig{Identity: testIdentity, Endpoints: map[string]string{"figma": endpoint}})
			if err := os.WriteFile(filepath.Join(root, configName), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(); err == nil {
				t.Fatal("unsafe endpoint was loaded")
			}
		})
	}
}
func TestTaskConfigRejectsSymlinksNonregularAndOversizedFiles(t *testing.T) {
	root := t.TempDir()
	taskEnvironment(t, root)
	path := filepath.Join(root, configName)
	outside := filepath.Join(t.TempDir(), "outside.json")
	raw, _ := json.Marshal(diskConfig{Identity: testIdentity, Endpoints: map[string]string{}})
	if err := os.WriteFile(outside, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("symlink configuration was loaded")
	}
	if cleanup, err := Write(root, testIdentity, nil); err == nil {
		cleanup()
		t.Fatal("symlink target was overwritten")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("directory configuration was loaded")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", maxConfigBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("oversized configuration was loaded")
	}
	linkedRoot := filepath.Join(t.TempDir(), "linked-root")
	if err := os.Symlink(root, linkedRoot); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", linkedRoot)
	if _, err := Load(); err == nil {
		t.Fatal("symlink task root was loaded")
	}
}
