package service

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// noteRuntimeUnusable leaves the refusal on the issue when an assignment cannot
// be enqueued because the assignee's agent CLI cannot run on its machine.
//
// Assignment is the trigger with no reply anyone reads: the API returns the
// updated issue, and nothing in it says "and by the way, nothing will run".
// Without this the user gets exactly the silence this change exists to remove
// (MUL-6164).
//
// Best-effort: the refusal is correct whether or not the note lands, so a
// failure here is logged rather than returned.
func (s *IssueService) noteRuntimeUnusable(ctx context.Context, issue db.Issue, verdict AgentVerdict) {
	name := ""
	shared := false
	if agent, err := s.Queries.GetAgent(ctx, issue.AssigneeID); err == nil {
		name = agent.Name
		shared = agent.WorkspaceID != issue.WorkspaceID
	}
	s.createSystemNotice(ctx, issue, RuntimeUnusableNotice(name, verdict, shared))
}

// noteVariableRefusal leaves the refusal on the issue when an assignment cannot
// be enqueued because the invoker's personal variables are missing or clash
// with the agent's own environment (spec C-10/C-11). Same reason as the runtime
// notice: assignment is a trigger with no reply the assigner reads.
//
// Best-effort, like noteRuntimeUnusable.
func (s *IssueService) noteVariableRefusal(ctx context.Context, issue db.Issue, err error) {
	name := ""
	if agent, aerr := s.Queries.GetAgent(ctx, issue.AssigneeID); aerr == nil {
		name = agent.Name
	}
	content, ok := VariableRefusalNoticeLang(name, err, NoticeLanguage(ctx))
	if !ok {
		return
	}
	s.createSystemNotice(ctx, issue, content)
}

// createSystemNotice writes one author_type='system' comment on the issue and
// publishes it. author_id is the zero UUID: the column is NOT NULL and clients
// branch on author_type, not the id value.
func (s *IssueService) createSystemNotice(ctx context.Context, issue db.Issue, content string) {
	created, err := s.Queries.CreateComment(ctx, db.CreateCommentParams{
		ID:          dbid.NewV7(),
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
		AuthorType:  "system",
		AuthorID:    pgtype.UUID{Valid: true},
		Content:     fieldlimit.TruncateCommentContent(content),
		Type:        "system",
		ParentID:    pgtype.UUID{Valid: false},
	})
	if err != nil {
		slog.Warn("system notice: create comment failed",
			"error", err, "issue_id", util.UUIDToString(issue.ID))
		return
	}
	comment := created.Comment()
	if s.Bus == nil {
		return
	}
	payload := map[string]any{
		"comment": map[string]any{
			"id":          util.UUIDToString(comment.ID),
			"issue_id":    util.UUIDToString(comment.IssueID),
			"author_type": comment.AuthorType,
			"author_id":   util.UUIDToString(comment.AuthorID),
			"content":     comment.Content,
			"type":        comment.Type,
			"revision":    comment.Revision,
		},
		"issue_title":    issue.Title,
		"issue_revision": created.IssueRevision,
	}
	AddCommentIssueTouch(payload, created.IssueUpdatedAt, created.IssueLastActivityAt)
	s.Bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: util.UUIDToString(issue.WorkspaceID),
		ActorType:   "system",
		Payload:     payload,
	})
}
