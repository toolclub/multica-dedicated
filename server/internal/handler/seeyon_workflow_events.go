package handler

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// PublishWorkflowReferenceChange reuses native Issue snapshots after the
// reference transaction commits. Private reference/chat content is not emitted.
func (h *Handler) PublishWorkflowReferenceChange(ctx context.Context, workspace pgtype.UUID, ids []pgtype.UUID) {
	issues := []db.Issue{}
	for _, id := range ids {
		issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: workspace, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			slog.WarnContext(ctx, "workflow reference event lookup failed", "error", err)
			continue
		}
		issues = append(issues, issue)
	}
	h.publishIssueSnapshots(ctx, issues, "system", "")
}
