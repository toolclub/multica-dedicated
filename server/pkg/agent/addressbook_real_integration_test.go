//go:build agentintegration

package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRealAddressbookRuntimeHandoff(t *testing.T) {
	requireRealAgentSmoke(t)
	manifest := os.Getenv("MULTICA_REAL_ADDRESSBOOK_FIXTURE")
	if !filepath.IsAbs(manifest) {
		t.Fatal("Set MULTICA_REAL_ADDRESSBOOK_FIXTURE to the isolated fixture's absolute manifest path")
	}
	script := filepath.Join("..", "..", "internal", "seeyon", "workflows", "verification", "addressbook", "real_model.py")
	cmd := exec.CommandContext(t.Context(), "python3", script, manifest)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
