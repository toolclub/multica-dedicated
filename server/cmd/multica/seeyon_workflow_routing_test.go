package main

import (
	"strings"
	"testing"
)

func TestWorkflowCommandRouting(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range rootCmd.Commands() {
		if seen[c.Name()] {
			t.Errorf("duplicate root command %q", c.Name())
		}
		seen[c.Name()] = true
	}
	for _, path := range []string{"workflow apply", "workflow execution confirm", "workflow list", "issue-workflow list", "issue-workflow handoff set", "project workflow get", "project workflow set"} {
		cmd, rest, err := rootCmd.Find(strings.Fields(path))
		if err != nil || len(rest) > 0 || cmd.CommandPath() != "multica "+path {
			t.Errorf("route %q: command %v, rest %v, error %v", path, cmd, rest, err)
		}
	}
}
