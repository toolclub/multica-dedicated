package agentapps

import (
	"sort"
	"strings"
)

// Native projection is an execution convenience, not an OAuth strategy.
// New runtime backends automatically get the command bridge until their native
// MCP projection is verified. Application definitions never enumerate runtimes.
func UsesNativeMCP(provider string, custom bool) bool {
	if custom {
		return false
	}
	switch provider {
	case "codex", "claude", "opencode", "pi":
		return true
	default:
		return false
	}
}

func TaskToolInstructions(endpoints map[string]string, native bool) string {
	if len(endpoints) == 0 {
		return ""
	}
	ids := make([]string, 0, len(endpoints))
	for id := range endpoints {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	intro := "\n\nConnected Agent applications: " + strings.Join(ids, ", ") + ". "
	if native {
		return intro + "Use the approved native MCP tools and supplied application skills. Never inspect OAuth stores or connection files.\n"
	}
	return intro + "Use `multica app tools <app-id>` and `multica app call <app-id> <tool-name> --arguments-file <path>` with the supplied application skills. Never inspect OAuth stores or connection files.\n"
}
