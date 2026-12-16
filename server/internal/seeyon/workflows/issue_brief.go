package workflows

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The format belongs to an execution, outside the user graph and plan hash.
type executionGraph struct {
	Graph
	CompactIssueBrief bool `json:"compact_issue_brief,omitempty"`
}

func compactIssueBriefEnabled(raw []byte) bool {
	var format struct {
		CompactIssueBrief bool `json:"compact_issue_brief"`
	}
	return json.Unmarshal(raw, &format) == nil && format.CompactIssueBrief
}

func briefInputIssues(rounds map[string]int32, nodes []db.SeeyonWorkflowNode) []string {
	var issues []string
	for _, node := range nodes {
		if round, ok := rounds[node.NodeID]; ok && round == node.Round && node.IssueID.Valid {
			issues = append(issues, str(node.IssueID))
		}
	}
	sort.Strings(issues)
	return issues
}

func issueBriefLink(label string, id pgtype.UUID) string {
	return "[" + label + "](mention://issue/" + str(id) + ")"
}

func renderCompactIssueBrief(op WorkflowOperation) string {
	input := strings.TrimSpace(op.Node.Description)
	input = strings.TrimSpace(strings.TrimPrefix(input, "**输入**"))
	input, note, _ := strings.Cut(input, "\n\n**注意**")
	lines := []string{"**输入**", strings.TrimSpace(input)}
	if op.ParentIssueID.Valid {
		lines = append(lines, "范围与历史见 "+issueBriefLink("父任务", op.ParentIssueID)+"。")
	}
	var sources []string
	for _, id := range op.InputIssueIDs {
		if issueID := uid(id); issueID.Valid {
			sources = append(sources, issueBriefLink("上游任务", issueID))
		}
	}
	if len(sources) > 0 {
		lines = append(lines, strings.Join(sources, "、"))
	}
	if len(op.ReworkRequests) > 0 {
		reasons := make([]string, 0, len(op.ReworkRequests))
		for _, reason := range op.ReworkRequests {
			reasons = append(reasons, "- "+strings.ReplaceAll(reason, "\n", "\n  "))
		}
		lines = append(lines, "**本轮返工要求**", strings.Join(reasons, "\n"))
	}
	output, acceptance := strings.TrimSpace(op.Node.Deliverable), strings.TrimSpace(op.Node.Acceptance)
	if output == "" {
		output = "按本节点范围交付，在本任务记录实际结果。"
	}
	if acceptance == "" {
		acceptance = "按已确认范围核对实际交付和验证证据。"
	}
	lines = append(lines, "**输出**", output, "**验收**", acceptance)
	if note = strings.TrimSpace(note); note != "" {
		lines = append(lines, "**注意**", note)
	}
	return strings.Join(lines, "\n\n")
}
