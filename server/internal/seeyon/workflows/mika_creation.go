package workflows

import (
	"context"
	"errors"
	"net/http"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type createDocumentRequest struct {
	PanelDraftKey    string `json:"panel_draft_key"`
	Name             string `json:"name"`
	Graph            *Graph `json:"graph"`
	TemplateID       string `json:"template_id"`
	TemplateRevision *int32 `json:"template_revision"`
	Project          string `json:"project_id"`
	Chat             string `json:"chat_session_id"`
	Issue            string `json:"issue_id"`
}

func (b *createDocumentRequest) bindMikaDraft(ctx context.Context, q *db.Queries, r *http.Request, ws pgtype.UUID, kind string) (db.SeeyonWorkflowMikaCreatorRow, error) {
	if b.Chat != "" || b.Issue != "" || (kind == "template" && b.TemplateID != "") {
		return db.SeeyonWorkflowMikaCreatorRow{}, Fail(403, "workflow_task_scope_mismatch")
	}
	creator, err := mikaCreator(ctx, q, r, ws)
	if err != nil || kind == "template" {
		return creator, err
	}
	if creator.IssueID.Valid {
		b.Issue = str(creator.IssueID)
	} else {
		b.Chat = str(creator.ChatSessionID)
	}
	return creator, nil
}

// Recheck the live task after resource locks. A retry may read its existing receipt but cannot replace the draft.
func (b *createDocumentRequest) mikaDraftReceipt(ctx context.Context, q *db.Queries, r *http.Request, ws, project pgtype.UUID, kind string, creator db.SeeyonWorkflowMikaCreatorRow, g Graph, sourceRevision pgtype.Int4) (map[string]any, error) {
	current, err := mikaCreator(ctx, q, r, ws)
	if err != nil {
		return nil, err
	}
	if current != creator {
		return nil, Fail(403, "workflow_task_scope_mismatch")
	}
	if kind == "template" {
		for _, n := range g.Nodes {
			if n.IssueID != "" {
				return nil, Fail(422, "template_cannot_bind")
			}
		}
	}
	existing, err := existingMikaDraft(ctx, q, ws, creator.UserID, kind, b.Name, uid(b.Chat), uid(b.Issue))
	if err != nil || !existing.ID.Valid {
		return nil, err
	}
	if kind == "template" {
		prior, err := DecodeGraph(existing.Graph)
		if err != nil {
			return nil, err
		}
		if existing.Published || !reflect.DeepEqual(prior, g) {
			return nil, Fail(409, "workflow_template_name_conflict")
		}
		// A template retry must not disclose revisions or issue facts from an existing document.
		return map[string]any{"id": existing.ID, "name": existing.Name, "kind": kind, "version": existing.Version, "published": false, "existing": true}, nil
	}
	if existing.ProjectID != project {
		return nil, Fail(409, "workflow_project_locked")
	}
	v, err := response(ctx, q, existing)
	if err != nil {
		return nil, err
	}
	v["existing"] = true
	// A chat or parent has one binding. Report the requested source separately
	// so an unchanged existing plan cannot look like a newly created revision.
	if b.TemplateID != "" {
		match := existing.SourceTemplateID == uid(b.TemplateID) && sourceRevision.Valid && existing.SourceTemplateRevision == sourceRevision
		v["template_match"] = match
		if !match {
			v["requested_template_id"] = b.TemplateID
			if sourceRevision.Valid {
				v["requested_template_revision"] = sourceRevision.Int32
			}
			v["next_action"] = "No new instance was created. This existing plan has a different or unverified source. Keep its tasks intact. Use a separate chat for an independent run, or edit this plan only if requested. Do not start it as the requested template."
		}
	}
	return v, nil
}

func mikaCreator(ctx context.Context, q *db.Queries, r *http.Request, ws pgtype.UUID) (db.SeeyonWorkflowMikaCreatorRow, error) {
	creator, err := q.SeeyonWorkflowMikaCreator(ctx, db.SeeyonWorkflowMikaCreatorParams{
		TaskID: uid(r.Header.Get("X-Task-ID")), AgentID: uid(r.Header.Get("X-Agent-ID")), WorkspaceID: ws,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = Fail(403, "workflow_task_context_required")
	}
	return creator, err
}

func existingMikaDraft(ctx context.Context, q *db.Queries, ws, user pgtype.UUID, kind, name string, chat, issue pgtype.UUID) (db.SeeyonWorkflowDocument, error) {
	var empty db.SeeyonWorkflowDocument
	key := "mika-reference:" + str(ws) + ":" + str(chat) + ":" + str(issue)
	if kind == "template" {
		key = "mika-template:" + str(ws) + ":" + str(user) + ":" + name
	}
	if err := q.SeeyonLockWorkflowCreation(ctx, key); err != nil {
		return empty, err
	}
	if kind == "template" {
		d, err := q.SeeyonFindOwnedWorkflowTemplate(ctx, db.SeeyonFindOwnedWorkflowTemplateParams{WorkspaceID: ws, OwnerID: user, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return empty, nil
		}
		return d, err
	}
	if issue.Valid {
		docs, err := q.SeeyonFindWorkflowIssueContext(ctx, db.SeeyonFindWorkflowIssueContextParams{WorkspaceID: ws, IssueID: issue})
		if err != nil || len(docs) == 0 {
			return empty, err
		}
		if docs[0].IssueID != issue {
			return empty, Fail(409, "workflow_inherited_reference")
		}
		return docs[0], nil
	}
	docs, err := q.SeeyonFindWorkflowContext(ctx, db.SeeyonFindWorkflowContextParams{WorkspaceID: ws, ChatSessionID: chat, IssueID: issue})
	if err != nil || len(docs) == 0 {
		return empty, err
	}
	return docs[0], nil
}
