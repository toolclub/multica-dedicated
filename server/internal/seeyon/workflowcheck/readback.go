package workflowcheck

import (
	"fmt"
	"strings"
	"unicode"
)

// The task receipt is server data, not model output. Keep the task's operations
// separate from the current state: a human or another run can act concurrently.
type Readback struct {
	TaskID    string      `json:"task_id"`
	Reference string      `json:"reference_id"`
	State     string      `json:"state"`
	Nodes     []Node      `json:"nodes"`
	Receipts  []Operation `json:"receipts"`
}

type Node struct {
	ID         string `json:"node_id"`
	Issue      string `json:"issue_id"`
	Identifier string `json:"identifier"`
	Round      int32  `json:"round"`
	State      string `json:"state"`
	Pending    bool   `json:"pending,omitempty"`
	Reviewable bool   `json:"reviewable,omitempty"`
}

type Operation struct {
	Node      string `json:"node_id"`
	Kind      string `json:"kind"`
	Round     int32  `json:"round"`
	State     string `json:"state"`
	Amendment bool   `json:"amendment,omitempty"`
}

// Provide a short independent status for this turn's decisions, or an open
// review on the triggering Issue. Do not turn idle workflow chats into reports.
func (r Readback) Reply(body, issue string, firstProposal bool) string {
	zh := strings.ContainsFunc(body, func(ch rune) bool { return unicode.Is(unicode.Han, ch) })
	local := func(en, cn string) string {
		if zh {
			return cn
		}
		return en
	}
	var facts []string
	seen := map[string]bool{}
	for _, op := range r.Receipts {
		if seen[op.Node] || op.Node == "" {
			continue
		}
		for _, n := range r.Nodes {
			if n.ID != op.Node || n.Identifier == "" {
				continue
			}
			round := op.Round
			var label string
			switch op.Kind {
			case "accept", "accept_evidence":
				switch {
				case op.State == "completed" && op.Round == n.Round && n.State == "accepted":
					label = local("accepted", "已验收")
				case op.State == "pending" || op.State == "working":
					label = local("acceptance submitted", "验收已提交，等待生效")
				default:
					label = local("current acceptance not confirmed", "当前验收未确认")
				}
			case "rework":
				switch {
				case op.State == "failed" || op.State == "abandoned" || op.State == "superseded":
					label = local("rework not confirmed", "返工未确认")
				case op.State != "completed" || n.Pending:
					label = local("rework pending", "返工等待处理")
				case op.Amendment:
					label = local("supplement recorded", "已保存补充要求")
				default:
					label = local("rework submitted", "返工已提交")
				}
			default:
				continue
			}
			// Queued requests and historical receipts may not have a target
			// round. Never attribute another member's later round to this task.
			if round > 0 {
				label = fmt.Sprintf(local("round %d", "第 %d 轮")+" · %s", round, label)
			}
			facts = append(facts, n.Identifier+" · "+label)
			seen[n.ID] = true
		}
		if len(facts) == 2 {
			break
		}
	}
	hasReceipt := len(facts) > 0
	if !hasReceipt {
		// Child comments concern that Issue only. In a parent or the original
		// chat, show up to two outstanding decisions, including manual work
		// eligible for direct acceptance before a separate in-review status.
		scope := r.Nodes
		for _, n := range r.Nodes {
			if issue != "" && n.Issue == issue {
				scope = []Node{n}
				break
			}
		}
		for _, n := range scope {
			if n.Identifier == "" {
				continue
			}
			switch {
			case n.Pending:
				facts = append(facts, n.Identifier+local(" has a pending action", " 正在处理"))
			case n.State == "review" || n.Reviewable:
				facts = append(facts, n.Identifier+local(" still awaits acceptance", " 仍待验收"))
			case n.Issue == issue && issue != "" && n.State == "running":
				facts = append(facts, n.Identifier+local(" is still in progress", " 仍在办理中"))
			}
			if len(facts) == 2 {
				break
			}
		}
	}
	if firstProposal && r.State == "unconfirmed" {
		facts = append(facts, local("plan saved, execution has not started", "方案已保存，尚未启动"))
	}
	if len(facts) == 0 {
		return body
	}
	if !hasReceipt && len(r.Nodes) != 0 {
		body = local("Mika’s notes (not an action receipt)", "Mika 说明（本次未查到验收或返工回执）") + "\n\n" + body
	}
	return local("Workflow status · ", "流程状态 · ") + strings.Join(facts, local("; ", "；")) + "\n\n" + body
}

const (
	unverifiedZH = "尚未核实流程操作是否生效，请以任务页的实际进展为准。\n\n"
	incompleteZH = "Mika 的补充核对未完成，以下为核对前的回复。\n\n"
	incompleteEN = "Mika’s check was incomplete. Earlier reply follows.\n\n"
)

// HasVerificationWarning detects the protocol notices emitted by installed
// daemons. Reply may prepend a receipt before an incomplete response.
func HasVerificationWarning(body string) bool {
	return strings.HasPrefix(body, unverifiedZH) || strings.Contains(body, incompleteZH) ||
		strings.Contains(body, incompleteEN) || strings.HasSuffix(body, "\n\n"+Unverified)
}

func UnverifiedReply(body string) string {
	if strings.ContainsFunc(body, func(ch rune) bool { return unicode.Is(unicode.Han, ch) }) {
		return unverifiedZH + body
	}
	return body + "\n\n" + Unverified
}

// IncompleteReply marks the earlier explanation separately from the independently verified receipt.
func IncompleteReply(body string) string {
	if strings.ContainsFunc(body, func(ch rune) bool { return unicode.Is(unicode.Han, ch) }) {
		return incompleteZH + body
	}
	return incompleteEN + body
}
