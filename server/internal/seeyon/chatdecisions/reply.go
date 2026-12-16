package chatdecisions

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type sourceKey struct{}

func WithSource(ctx context.Context, id pgtype.UUID) context.Context {
	return context.WithValue(ctx, sourceKey{}, id)
}

// HasSource identifies a reply that must be committed as its own turn.
func HasSource(ctx context.Context) bool {
	source, _ := ctx.Value(sourceKey{}).(pgtype.UUID)
	return source.Valid
}

// Resolved checks the chat tail under the send transaction's session lock.
// An ordinary typed reply never carries a source, even if it matches a label.
func Resolved(ctx context.Context, q *db.Queries, session db.ChatSession, content string) (bool, error) {
	id, ok := ctx.Value(sourceKey{}).(pgtype.UUID)
	if !ok {
		return false, nil
	}
	latest, err := q.SeeyonLatestChatDecisionSource(ctx, db.SeeyonLatestChatDecisionSourceParams{
		WorkspaceID: session.WorkspaceID, ChatSessionID: session.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if latest.ID != id || latest.Role != "assistant" || latest.MessageKind != protocol.ChatMessageKindMessage || latest.FailureReason.String != "" {
		return true, nil
	}
	var choices []protocol.ChatQuickAction
	if json.Unmarshal(latest.QuickActions, &choices) != nil || len(choices) < 2 || len(choices) > 3 {
		return true, nil
	}
	matched := false
	for _, choice := range choices {
		if !choice.Decision {
			return true, nil
		}
		matched = matched || choice.Label == content
	}
	return !matched, nil
}
