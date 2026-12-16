package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func validateProject(ctx context.Context, q *db.Queries, ws, project pgtype.UUID) error {
	if !project.Valid {
		return nil
	}
	if _, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: project, WorkspaceID: ws}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Fail(404, "workflow_project_unavailable")
		}
		return err
	}
	return nil
}

// bindProject freezes the destination once a coordinating Issue exists.
func bindProject(ctx context.Context, q *db.Queries, d *db.SeeyonWorkflowDocument, issueID pgtype.UUID) error {
	issue, err := q.GetIssue(ctx, issueID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Fail(404, "workflow_issue_unavailable")
		}
		return err
	}
	if issue.WorkspaceID != d.WorkspaceID {
		return Fail(404, "workflow_project_unavailable")
	}
	if d.ProjectID.Valid && d.ProjectID != issue.ProjectID {
		return Fail(422, "workflow_project_mismatch")
	}
	if !d.ProjectLocked {
		d.ProjectID = issue.ProjectID
	}
	d.ProjectLocked = true
	return nil
}

// IssueProject inherits the chosen project before the existing Issue create path
// validates/inserts it. Authorization is still checked by CaptureCreatedIssue in
// that same transaction, so a forged selection cannot commit a resource.
func IssueProject(ctx context.Context, q *db.Queries, ws, parent, sourceTask, requested pgtype.UUID) (pgtype.UUID, error) {
	var doc db.SeeyonWorkflowDocument
	var err error
	if parent.Valid {
		docs, e := q.SeeyonFindWorkflowIssueContext(ctx, db.SeeyonFindWorkflowIssueContextParams{WorkspaceID: ws, IssueID: parent})
		if e != nil {
			return requested, e
		}
		if len(docs) == 0 {
			return requested, nil
		}
		doc = docs[0]
	} else if s, ok := ctx.Value(selectionKey{}).(selection); ok && s.ID != "" {
		doc, err = q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: uid(s.ID), WorkspaceID: ws})
	} else if sourceTask.Valid {
		doc, err = q.SeeyonGetWorkflowSnapshotDocument(ctx, sourceTask)
	} else {
		return requested, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return requested, nil
	}
	if err != nil {
		return requested, err
	}
	if doc.WorkspaceID != ws || doc.DeletedAt.Valid {
		return requested, nil
	}
	if doc.ProjectRequired && !doc.ProjectID.Valid {
		return requested, Fail(422, "workflow_project_required")
	}
	if !doc.ProjectID.Valid {
		return requested, nil
	}
	if requested.Valid && requested != doc.ProjectID {
		return requested, Fail(422, "workflow_project_mismatch")
	}
	return doc.ProjectID, nil
}
