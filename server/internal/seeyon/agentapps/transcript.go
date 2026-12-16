package agentapps

import (
	"strings"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/taskbridge"
)

// Models consume the full command result before it reaches this transcript
// boundary. Keep the Agent Log from becoming a second provider-payload store,
// including when a runtime nests or JSON-escapes its shell output.
func ToolTranscriptOutput(output string) string {
	if strings.Contains(output, taskbridge.PrivateResultMarker) {
		return "Application tool returned a private result; payload omitted from Agent Log."
	}
	return output
}
