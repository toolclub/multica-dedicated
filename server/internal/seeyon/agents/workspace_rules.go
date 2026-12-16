package agents

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type workspaceSnapshot struct {
	*protocol.WorkspaceFileResult
	HasRules bool `json:"has_rules,omitempty"`
}

var managedWorkspaceBlocks = []*regexp.Regexp{
	regexp.MustCompile(`(?s)<!-- workspace-compose:platform:start -->.*?<!-- workspace-compose:platform:end -->`),
	regexp.MustCompile(`(?s)<!-- workspace-compose:workflow:start -->.*?<!-- workspace-compose:workflow:end -->`),
	regexp.MustCompile(`(?s)<!-- CODEGRAPH_START -->.*?<!-- CODEGRAPH_END -->`),
	regexp.MustCompile(`(?s)<!-- BEGIN MULTICA-RUNTIME \(auto-managed; do not edit\) -->.*?<!-- END MULTICA-RUNTIME -->`),
	regexp.MustCompile(`(?m)^<!-- MULTICA-RUNTIME original-boundary: [^\r\n]* -->\r?\n?`),
}

func workspaceGuidance(content string) string {
	for _, block := range managedWorkspaceBlocks {
		content = block.ReplaceAllString(content, "")
	}
	content = strings.TrimSpace(strings.TrimPrefix(content, "\ufeff"))
	first := strings.ToLower(strings.TrimSpace(strings.SplitN(content, "\n", 2)[0]))
	if first == "# installed agent guidance" || strings.HasPrefix(first, "<!-- generated") || strings.HasPrefix(first, "<!-- auto-generated") || strings.HasPrefix(first, "<!-- imported") {
		return ""
	}
	for _, marker := range []string{"<!-- workspace-compose:", "<!-- CODEGRAPH_", "<!-- BEGIN MULTICA-RUNTIME", "<!-- END MULTICA-RUNTIME", "<!-- MULTICA-RUNTIME original-boundary:", ".agents/multica/memory/"} {
		if strings.Contains(content, marker) {
			return ""
		}
	}
	return content
}

func sensitiveWorkspaceFile(content string) bool {
	finding := ScanText(content)
	return finding != "" && finding != "personal_absolute_path"
}

func manualWorkspaceRules(ctx context.Context, q *db.Queries, workspace, agent, owner string) ([]agentmemory.Entry, error) {
	raw, err := q.SeeyonManualWorkspaceRules(ctx, db.SeeyonManualWorkspaceRulesParams{WorkspaceID: workspace, AgentID: agent, OwnerID: owner})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	content := workspaceGuidance(raw)
	if content == "" || sensitiveWorkspaceFile(raw) {
		return nil, nil
	}
	parts := splitMemoryContent(content)
	entries := make([]agentmemory.Entry, 0, len(parts))
	for i, part := range parts {
		title := "AGENTS.md"
		if len(parts) > 1 {
			title = fmt.Sprintf("AGENTS.md (%d/%d)", i+1, len(parts))
		}
		id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workspace-guidance:%s:%d", agent, i))).String()
		entries = append(entries, agentmemory.Entry{ID: id, Kind: "rule", Title: title, Content: part, Checksum: agentmemory.Digest(part), Scope: "agent", Selected: true, RequiredRead: true, LoadMode: "always"})
	}
	return entries, nil
}

// Older runtimes cannot distinguish a missing root from other root access failures.
// Treat their ambiguous result as a withdrawal until the owner verifies the source again.
// Temporary transport or scheduling failures retain its last confirmed contents.
func invalidWorkspaceSnapshot(code string) bool {
	switch code {
	case "workspace_file_root_changed", "workspace_file_root_invalid", "workspace_file_root_unavailable", "workspace_file_missing", "workspace_file_sensitive", "workspace_file_invalid_text", "workspace_file_not_regular", "workspace_file_too_large":
		return true
	}
	return false
}
