//go:build agentintegration

package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The local fixture supplies an online real-model runtime, an isolated project
// mount and mock LDAP. No account or model is accessed by the default Go suite.
func TestRealRequirementQuickStartWorkflow(t *testing.T) {
	requireRealAgentSmoke(t)
	if !filepath.IsAbs(os.Getenv("MULTICA_QUICK_START_FIXTURE")) {
		t.Fatal("MULTICA_QUICK_START_FIXTURE must be the absolute path to the local fixture manifest")
	}
	cmd := exec.CommandContext(t.Context(), "pnpm", "exec", "playwright", "test",
		"e2e/seeyon-requirement-quick-start-real.spec.ts")
	cmd.Dir = filepath.Join("..", "..", "..")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
