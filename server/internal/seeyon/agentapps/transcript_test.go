package agentapps

import (
	"strings"
	"testing"
)

func TestApplicationCommandPayloadIsNotStoredInAgentLog(t *testing.T) {
	for _, output := range []string{
		`{"_multica_private_tool_result":true,"content":[{"text":"private-design"}]}`,
		`{"stdout":"{\"_multica_private_tool_result\":true,\"content\":[\"private-design\"]}"}`,
	} {
		got := ToolTranscriptOutput(output)
		if strings.Contains(got, "private-design") || !strings.Contains(got, "omitted") {
			t.Fatal("application command result escaped its transcript privacy boundary")
		}
	}
	if got := ToolTranscriptOutput("ordinary build output"); got != "ordinary build output" {
		t.Fatal("unrelated command output was hidden")
	}
}
