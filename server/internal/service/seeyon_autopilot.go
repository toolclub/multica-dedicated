package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	webhookpolicy "github.com/multica-ai/multica/server/internal/seeyon/webhooks"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (s *AutopilotService) authorizeSeeyonAutopilot(ctx context.Context, ap db.Autopilot, actor, trigger pgtype.UUID, createdAt pgtype.Timestamptz) error {
	if s.TaskSvc == nil || s.TaskSvc.AuthorizeExecution == nil {
		return nil
	}
	if !actor.Valid {
		actor = ResolveAutopilotTriggerPrincipal(ctx, s.Queries, trigger, ap.ID, ap.WorkspaceID)
	}
	return webhookpolicy.Authorize(ctx, s.TaskSvc.AuthorizeExecution, actor, createdAt)
}
