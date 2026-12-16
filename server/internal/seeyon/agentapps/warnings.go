package agentapps

import (
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

const WarningEventTool = "multica.app.unavailable"

func ApplicationWarningSummary(warnings []protocol.AgentAppWarning) string {
	var out strings.Builder
	out.WriteString("Applications not enabled for this task:\n")
	for _, warning := range warnings {
		fmt.Fprintf(&out, "- %s: %s\n", warning.PluginID, warning.Code)
	}
	out.WriteString("Other work can continue. Repair the connection in Agent > Apps before using these applications.\n")
	return out.String()
}
