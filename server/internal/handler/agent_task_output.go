package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// quickCreateTitleHintMaxRunes caps the activity-row title derived from a
// quick-create prompt. The prompt is a paragraph, not a title.
const quickCreateTitleHintMaxRunes = 120

// quickCreateAttachmentMarkdown strips the attachment syntax the composer
// inlines into the prompt, so the derived title reads as the user's words.
var quickCreateAttachmentMarkdown = regexp.MustCompile(`!file\[[^\]]*\]\([^)]*\)`)

// isQuickCreateTask reports whether the run's typed context marks a
// quick-create job: the run's whole purpose is to create an issue, so it has no
// issue_id until the completion-time link writes one back.
func isQuickCreateTask(task db.AgentTaskQueue) bool {
	var payload struct {
		Type string `json:"type"`
	}
	if len(task.Context) == 0 || json.Unmarshal(task.Context, &payload) != nil {
		return false
	}
	return payload.Type == service.QuickCreateContextType
}

// quickCreateTitleHint derives the first line of what the user submitted to
// "assign work" (attachments and surrounding blank lines removed). The activity
// row shows it while the run is still creating its issue; without it the row
// only has a generic "creating issue" label and the work is unrecognizable.
func quickCreateTitleHint(task db.AgentTaskQueue) string {
	var payload struct {
		Type   string `json:"type"`
		Prompt string `json:"prompt"`
	}
	if len(task.Context) == 0 || json.Unmarshal(task.Context, &payload) != nil {
		return ""
	}
	if payload.Type != service.QuickCreateContextType {
		return ""
	}
	text := quickCreateAttachmentMarkdown.ReplaceAllString(payload.Prompt, "")
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return truncateRunes(line, quickCreateTitleHintMaxRunes)
		}
	}
	return ""
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

// hydrateCreatedIssues links quick-create runs to the issue each one created.
// LinkTaskToIssue writes that link back only when a run completes, so a running
// row — and a run whose best-effort write failed — has no issue_id; the issue's
// own origin points back at the task from the moment it is created. Best-effort:
// a read failure only costs the row its jump target.
func (h *Handler) hydrateCreatedIssues(ctx context.Context, workspaceID string, tasks []db.AgentTaskQueue, resp []AgentTaskResponse) {
	taskIDs := make([]pgtype.UUID, 0, len(tasks))
	for _, task := range tasks {
		if task.IssueID.Valid || !isQuickCreateTask(task) {
			continue
		}
		taskIDs = append(taskIDs, task.ID)
	}
	if len(taskIDs) == 0 {
		return
	}
	rows, err := h.Queries.ListQuickCreateIssueIDsByOriginTask(ctx, db.ListQuickCreateIssueIDsByOriginTaskParams{
		WorkspaceID: parseUUID(workspaceID),
		TaskIds:     taskIDs,
	})
	if err != nil {
		slog.Warn("hydrate created issues failed", "workspace_id", workspaceID, "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	prefix := h.getIssuePrefix(ctx, parseUUID(workspaceID))
	createdByTask := make(map[string]AgentTaskCreatedIssue, len(rows))
	for _, row := range rows {
		createdByTask[uuidToString(row.OriginID)] = AgentTaskCreatedIssue{
			ID:         uuidToString(row.ID),
			Identifier: prefix + "-" + strconv.Itoa(int(row.Number)),
			Title:      row.Title,
		}
	}
	for i := range resp {
		created, ok := createdByTask[resp[i].ID]
		if !ok {
			continue
		}
		resp[i].CreatedIssue = &created
	}
}
