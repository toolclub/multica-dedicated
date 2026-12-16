// Package chatdecisions handles choices requested by Mika in direct chat.
// A choice is a visible reply, never a separate command or authorization.
package chatdecisions

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

const Instructions = "\n\nFor pending choices, explain the impact. End the final reply, even after verification, with this exact fence and 2–3 distinct replies in the member's language. Each button sends its exact text. Never reconfirm clear requests. Example for workflow purpose only\n```quick-actions\n{\"choices\":[\"这次直接安排任务\",\"保存为可复用模板，本次不执行\"]}\n```"

// Parse accepts only complete choices. Never truncate a label, drop a
// qualifier or accept a second, hidden prompt.
func Parse(raw string) []protocol.ChatQuickAction {
	var payload struct {
		Choices []string `json:"choices"`
	}
	if len(raw) > 4096 || json.Unmarshal([]byte(raw), &payload) != nil || len(payload.Choices) < 2 || len(payload.Choices) > 3 {
		return nil
	}
	actions := make([]protocol.ChatQuickAction, 0, len(payload.Choices))
	for _, v := range payload.Choices {
		label := strings.TrimSpace(v)
		if label == "" || utf8.RuneCountInString(label) > 80 || strings.IndexFunc(label, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) >= 0 || redact.Text(label) != label {
			return nil
		}
		for _, other := range actions {
			if strings.EqualFold(label, other.Label) {
				return nil
			}
		}
		actions = append(actions, protocol.ChatQuickAction{Label: label, Prompt: label, Decision: true})
	}
	return actions
}

func Recorded(raw []byte) bool {
	if len(raw) <= 2 {
		return false
	}
	var actions []protocol.ChatQuickAction
	return json.Unmarshal(raw, &actions) == nil && len(actions) > 0 && actions[0].Decision
}
