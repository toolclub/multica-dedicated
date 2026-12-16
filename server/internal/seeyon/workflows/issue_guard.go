package workflows

import (
	"context"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/ldapauth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// GuardIssueUpdate protects workflow handoffs without changing the core task
// engine: a caller must settle existing executions before replacing an actor.
func GuardIssueUpdate(ctx context.Context, q *db.Queries, p db.UpdateIssueParams) error {
	current, err := q.GetIssue(ctx, p.ID)
	if err != nil {
		return err
	}
	relevant, err := issueGuardRelevant(ctx, q, current.WorkspaceID, p.ID)
	if err != nil {
		return err
	}
	if !relevant {
		if statusIntent(ctx).observed() {
			return Fail(409, "workflow_binding_changed")
		}
		return nil
	}
	current, err = q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: current.ID, WorkspaceID: current.WorkspaceID})
	if err != nil {
		return err
	}
	if memo, _ := ctx.Value(issueGuardContextKey{}).(*issueGuardScope); memo != nil {
		memo.previousStatus = current.Status
	}
	if err := GuardManagedIssueUpdate(ctx, q, current, p); err != nil {
		return err
	}
	docs, err := q.SeeyonFindWorkflowIssueContext(ctx, db.SeeyonFindWorkflowIssueContextParams{WorkspaceID: current.WorkspaceID, IssueID: current.ID})
	if err != nil {
		return err
	}
	if len(docs) == 0 {
		return nil
	}
	d := docs[0]
	if d.ProjectLocked && current.ProjectID != p.ProjectID {
		return Fail(409, "workflow_project_locked")
	}
	if current.AssigneeType == p.AssigneeType && current.AssigneeID == p.AssigneeID {
		return nil
	}
	busy, err := q.SeeyonWorkflowHasUnsettledExecution(ctx, db.SeeyonWorkflowHasUnsettledExecutionParams{IssueID: current.ID, RequireStopReceipt: ldapauth.Only()})
	if err != nil {
		return err
	}
	if busy {
		return Fail(409, "workflow_execution_unsettled")
	}
	return nil
}

type issueGuardContextKey struct{}
type issueGuardScope struct {
	id, workspace  pgtype.UUID
	relevant       bool
	checked        bool
	previousStatus string
	statusChanged  bool
	withdrawnRuns  []db.AgentTaskQueue
}

// WithIssueGuardContext shares one relevance decision across admission and the
// receipt hook in the same native write transaction. It is never persisted.
func WithIssueGuardContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, issueGuardContextKey{}, &issueGuardScope{})
}
func issueGuardRelevant(ctx context.Context, q *db.Queries, ws, id pgtype.UUID) (bool, error) {
	memo, _ := ctx.Value(issueGuardContextKey{}).(*issueGuardScope)
	if memo != nil && memo.checked && memo.id == id && memo.workspace == ws {
		return memo.relevant, nil
	}
	relevant, err := q.SeeyonWorkflowIssueGuardRelevant(ctx, db.SeeyonWorkflowIssueGuardRelevantParams{WorkspaceID: ws, ID: id})
	if err == nil && memo != nil {
		memo.id = id
		memo.workspace = ws
		memo.relevant = relevant
		memo.checked = true
	}
	return relevant, err
}
