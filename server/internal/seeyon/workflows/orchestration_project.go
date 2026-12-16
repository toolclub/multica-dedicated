package workflows

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ValidateOrchestrationProject checks the native project's status pipeline
// without changing its configuration. Node ownership and column handoffs must
// not independently dispatch the same Issue.
func ValidateOrchestrationProject(ctx context.Context, q issueworkflow.Querier, workspaceID, projectID pgtype.UUID) error {
	if !projectID.Valid {
		return Fail(422, "workflow_project_required")
	}
	definition, _, err := issueworkflow.ForProject(ctx, q, workspaceID, projectID)
	if err != nil {
		return err
	}
	if definition == nil {
		return Fail(422, "workflow_project_unavailable")
	}
	return validateOrchestrationProjectDefinition(*definition)
}

func validateOrchestrationProjectDefinition(definition issueworkflow.Definition) error {
	// Managed issues retain their lifecycle even if Default hides a column.
	// Named project workflows enforce their explicit allowed set.
	if !definition.IsDefault {
		for _, status := range []string{"backlog", "in_progress", "in_review"} {
			if !definition.Has(status) {
				return Fail(409, "workflow_project_statuses_required")
			}
		}
	}
	return nil
}

// CheckCreateStatus keeps a new node parked until its dependencies are met.
// Only the internal create operation has this binding before the issue exists.
func CheckCreateStatus(ctx context.Context, def *issueworkflow.Definition, status string) error {
	if def != nil && def.IsDefault && status == issuestatus.Backlog {
		if op, ok := ctx.Value(managedOperationKey{}).(managedOperation); ok && op.kind == OperationCreate {
			return nil
		}
	}
	return issueworkflow.CheckStatus(def, status)
}

// OwnsIssueStatus distinguishes the coordinating parent and its bound nodes
// from ordinary issues in the same project, including after a plan is edited.
func OwnsIssueStatus(ctx context.Context, q *db.Queries, issue db.Issue) (bool, error) {
	if !issue.ID.Valid {
		return false, nil
	}
	return q.SeeyonIssueUsesOrchestration(ctx, db.SeeyonIssueUsesOrchestrationParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
}
