package workflows

import (
	"context"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// LockIssueDeletionEffects runs after all Issue/workflow locks and final guards.
// Callbacks can lock a task/run before its Issue, so never wait for those rows
// while holding the Issue: let the delete roll back and be retried instead.
func LockIssueDeletionEffects(ctx context.Context, q *db.Queries, issues []db.Issue) error {
	groups := map[pgtype.UUID][]pgtype.UUID{}
	for _, issue := range issues {
		groups[issue.WorkspaceID] = append(groups[issue.WorkspaceID], issue.ID)
	}
	workspaces := make([]pgtype.UUID, 0, len(groups))
	for ws := range groups {
		workspaces = append(workspaces, ws)
	}
	sort.Slice(workspaces, func(i, j int) bool { return str(workspaces[i]) < str(workspaces[j]) })
	busy := func(err error) error {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
			return Fail(409, "workflow_resource_busy")
		}
		return err
	}
	for _, ws := range workspaces {
		if _, err := q.SeeyonLockIssueDeletionActiveTasks(ctx, db.SeeyonLockIssueDeletionActiveTasksParams{WorkspaceID: ws, IssueIds: groups[ws]}); err != nil {
			return busy(err)
		}
		if _, err := q.SeeyonLockIssueDeletionAutopilotState(ctx, db.SeeyonLockIssueDeletionAutopilotStateParams{WorkspaceID: ws, IssueIds: groups[ws]}); err != nil {
			return busy(err)
		}
	}
	return nil
}
