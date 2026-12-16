// seeyon: 指派触发的入队被个人变量拒绝时，把原因留在 issue 上。
//
// Assignment is a trigger with no reply the assigner reads: the API returns the
// updated issue and nothing in it says "and no run started". The service-level
// create path already leaves a system comment; the handler-level assign path
// used to discard the enqueue error. This mirrors noteRuntimeUnusable.
package handler

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// noteVariableRefusal writes one system comment when the enqueue was refused
// for a missing or conflicting personal variable. Best-effort: the refusal is
// already correct whether or not the note lands.
func (h *Handler) noteVariableRefusal(ctx context.Context, issue db.Issue, err error, lang string) {
	agentID := issue.AssigneeID
	// A squad assignment runs its leader; name the leader, not the squad id.
	if issue.AssigneeType.Valid && issue.AssigneeType.String == "squad" {
		if squad, serr := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
			ID:          issue.AssigneeID,
			WorkspaceID: issue.WorkspaceID,
		}); serr == nil {
			agentID = squad.LeaderID
		}
	}
	name := ""
	if agent, aerr := h.Queries.GetAgent(ctx, agentID); aerr == nil {
		name = agent.Name
	}
	content, ok := service.VariableRefusalNoticeLang(name, err, lang)
	if !ok {
		return
	}
	created, cerr := h.Queries.CreateComment(ctx, db.CreateCommentParams{
		ID:          dbid.NewV7(),
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
		AuthorType:  "system",
		AuthorID:    pgtype.UUID{Valid: true},
		Content:     content,
		Type:        "system",
		ParentID:    pgtype.UUID{Valid: false},
	})
	if cerr != nil {
		slog.Warn("variable refusal notice: create system comment failed",
			"error", cerr,
			"issue_id", util.UUIDToString(issue.ID))
		return
	}
	comment := created.Comment()
	h.publish(protocol.EventCommentCreated, util.UUIDToString(issue.WorkspaceID), "system", "", map[string]any{
		"comment":             commentToResponse(comment, nil, nil),
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	})
}
