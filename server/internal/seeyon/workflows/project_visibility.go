package workflows

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func hiddenProjects(ctx context.Context, q *db.Queries, ws, user pgtype.UUID) (projectaccess.Hidden, error) {
	if run, ok := middleware.TaskRunFromContext(ctx); ok {
		human := run.OriginatorID
		if !human.Valid {
			human = run.AccountableID
		}
		return projectaccess.ForPrincipals(ctx, q, ws, human, run.AgentOwnerID)
	}
	if m, ok := middleware.MemberFromContext(ctx); ok && m.WorkspaceID == ws && m.UserID == user {
		return projectaccess.ForMember(ctx, q, m)
	}
	return projectaccess.ForPrincipals(ctx, q, ws, user)
}

// A reference can name issues outside its destination project. Check both
// the draft and applied graph before exposing a reference or its live facts.
func checkReferenceVisibility(ctx context.Context, q *db.Queries, hidden projectaccess.Hidden, d db.SeeyonWorkflowDocument) error {
	if d.Kind != "reference" || hidden.Empty() {
		return nil
	}
	if !hidden.CanSeeProject(d.ProjectID) {
		return Fail(404, "workflow_not_found")
	}
	ids := []pgtype.UUID{}
	if d.IssueID.Valid {
		ids = append(ids, d.IssueID)
	}
	graphs := [][]byte{d.Graph}
	if d.ActiveRevision.Valid {
		rev, err := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
		if err != nil {
			return err
		}
		graphs = append(graphs, rev.Graph)
	}
	for _, raw := range graphs {
		g, err := DecodeGraph(raw)
		if err != nil {
			return err
		}
		for _, n := range g.Nodes {
			if id := uid(n.IssueID); id.Valid {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.ListIssueProjectIDs(ctx, ids)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if !hidden.CanSeeProject(row.ProjectID) {
			return Fail(404, "workflow_not_found")
		}
	}
	return nil
}

func checkMemberReference(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, user pgtype.UUID) error {
	if d.Kind != "reference" {
		return nil
	}
	hidden, err := hiddenProjects(ctx, q, d.WorkspaceID, user)
	if err != nil {
		return err
	}
	return checkReferenceVisibility(ctx, q, hidden, d)
}

// Revocation also applies to frozen chat snapshots re-delivered after a retry.
func checkRunReference(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, task db.AgentTaskQueue) error {
	if !task.AgentID.Valid {
		return Fail(404, "workflow_not_found")
	}
	a, err := q.GetAgent(ctx, task.AgentID)
	if err != nil {
		return err
	}
	hidden, err := projectaccess.ForPrincipals(ctx, q, d.WorkspaceID, projectaccess.RunPrincipals(task, a.OwnerID)...)
	if err != nil {
		return err
	}
	return checkReferenceVisibility(ctx, q, hidden, d)
}
