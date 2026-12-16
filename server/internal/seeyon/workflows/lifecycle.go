package workflows

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// DeleteWorkspace is called inside the existing workspace teardown transaction.
func DeleteWorkspace(ctx context.Context, q *db.Queries, ws pgtype.UUID) error {
	// Confirm locks its document before its execution. Teardown takes the same
	// order before removing children, so neither side can strand a new execution.
	if _, err := q.SeeyonLockWorkflowWorkspaceDocuments(ctx, ws); err != nil {
		return err
	}
	if err := DeleteExecutionWorkspace(ctx, q, ws); err != nil {
		return err
	}
	for _, remove := range []func(context.Context, pgtype.UUID) error{q.SeeyonDeleteWorkflowWorkspaceSnapshots, q.SeeyonDeleteWorkflowWorkspaceRevisions, q.SeeyonDeleteWorkflowWorkspaceDocuments, q.SeeyonDeleteWorkflowWorkspaceConfig} {
		if e := remove(ctx, ws); e != nil {
			return e
		}
	}
	return nil
}
