package workflows

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A retry belongs to one workspace member and one new editor, even when
// several members start with identically named blank templates.
func ensurePanelTemplate(ctx context.Context, q *db.Queries, ws, member pgtype.UUID, key, name string, graph []byte) (db.SeeyonWorkflowDocument, error) {
	id := pgtype.UUID{Bytes: uuid.NewSHA1(uuid.UUID(ws.Bytes), []byte("template-panel/"+str(member)+"/"+key)), Valid: true}
	if err := q.SeeyonEnsurePanelTemplate(ctx, db.SeeyonEnsurePanelTemplateParams{ID: id, WorkspaceID: ws, OwnerID: member, Name: name, Graph: graph}); err != nil {
		return db.SeeyonWorkflowDocument{}, err
	}
	d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: id, WorkspaceID: ws})
	if err == nil && (d.Kind != "template" || d.OwnerID != member || d.DeletedAt.Valid) {
		return db.SeeyonWorkflowDocument{}, Fail(404, "workflow_not_found")
	}
	return d, err
}

func findPanelChat(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, member, agent pgtype.UUID) (db.ChatSession, error) {
	instance := d.Kind == "reference" && d.IssueID.Valid && d.ActiveRevision.Valid
	template := d.Kind == "template" && !d.IssueID.Valid
	if d.DeletedAt.Valid || !(instance || template) {
		return db.ChatSession{}, Fail(404, "workflow_not_found")
	}
	chat, err := q.SeeyonFindWorkflowPanelChat(ctx, db.SeeyonFindWorkflowPanelChatParams{
		WorkspaceID: d.WorkspaceID, DocumentID: d.ID, IssueID: d.IssueID, CreatorID: member, AgentID: agent, ProjectID: d.ProjectID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.ChatSession{}, nil
	}
	return chat, err
}

// Opening a map never creates an empty chat or exposes the original planner's conversation.
func (a *API) PanelChat(w http.ResponseWriter, r *http.Request) {
	ws, member := scope(r)
	agent := uid(r.URL.Query().Get("agent_id"))
	d, err := a.Q.SeeyonGetWorkflow(r.Context(), db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: uid(chi.URLParam(r, "workflowID"))})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		WriteError(w, err)
		return
	}
	if !agent.Valid || machine(r) || !member.Valid || d.Kind != kind(r) || !a.allowed(r.Context(), a.Q, r, d) {
		WriteError(w, Fail(404, "workflow_not_found"))
		return
	}
	chat, err := findPanelChat(r.Context(), a.Q, d, member, agent)
	if err != nil {
		WriteError(w, err)
		return
	}
	write(w, http.StatusOK, map[string]string{"session_id": str(chat.ID)})
}

// CreatePanelChat runs under the ordinary chat creation transaction, after the
// native invocation and project checks. The document lock serializes first sends.
func CreatePanelChat(ctx context.Context, q *db.Queries, params db.CreateChatSessionParams, document pgtype.UUID) (db.ChatSession, error) {
	d, err := q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: params.WorkspaceID, ID: document})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.ChatSession{}, Fail(404, "workflow_not_found")
	}
	if err != nil {
		return db.ChatSession{}, err
	}
	if d.ProjectID != params.ProjectID {
		return db.ChatSession{}, Fail(409, "workflow_project_mismatch")
	}
	chat, err := findPanelChat(ctx, q, d, params.CreatorID, params.AgentID)
	if err != nil || chat.ID.Valid {
		return chat, err
	}
	chat, err = q.CreateChatSession(ctx, params)
	if err != nil {
		return chat, err
	}
	err = q.SeeyonBindWorkflowPanelChat(ctx, db.SeeyonBindWorkflowPanelChatParams{WorkspaceID: d.WorkspaceID, ChatSessionID: chat.ID, DocumentID: d.ID, IssueID: d.IssueID})
	return chat, err
}

type panelKey struct{}

// The chat's target is server-owned, including when reopened from chat history.
func WithPanelChat(ctx context.Context, q *db.Queries, session db.ChatSession, member string) (context.Context, error) {
	panel, err := q.SeeyonGetWorkflowPanelChat(ctx, db.SeeyonGetWorkflowPanelChatParams{WorkspaceID: session.WorkspaceID, ChatSessionID: session.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ctx, nil
	}
	if err != nil {
		return ctx, err
	}
	if session.CreatorID != uid(member) {
		return ctx, Fail(404, "workflow_not_found")
	}
	ctx = WithSelection(ctx, str(panel.DocumentID), 0, member)
	return context.WithValue(ctx, panelKey{}, panel), nil
}

// Instance turns freeze the active revision. Templates edit the latest draft
// by ID and never produce an instance snapshot or a plan confirmation.
func capturePanel(ctx context.Context, q *db.Queries, p db.SeeyonWorkflowPanelChat, d db.SeeyonWorkflowDocument, chat, task pgtype.UUID) (db.SeeyonWorkflowTaskSnapshot, error) {
	if d.DeletedAt.Valid || d.ID != p.DocumentID || d.WorkspaceID != p.WorkspaceID || d.IssueID != p.IssueID || chat != p.ChatSessionID || !task.Valid {
		return db.SeeyonWorkflowTaskSnapshot{}, Fail(404, "workflow_not_found")
	}
	if d.Kind == "template" && !p.IssueID.Valid {
		return db.SeeyonWorkflowTaskSnapshot{}, nil
	}
	if d.Kind != "reference" || !p.IssueID.Valid || !d.ActiveRevision.Valid {
		return db.SeeyonWorkflowTaskSnapshot{}, Fail(404, "workflow_not_found")
	}
	rev, err := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
	if err != nil {
		return db.SeeyonWorkflowTaskSnapshot{}, err
	}
	return capturePlanSnapshot(ctx, q, task, d, rev)
}

// A template panel already has a draft even on its first turn. A create
// retry must neither fork a second template nor start a workflow instance.
func (a *API) servePanelTemplate(w http.ResponseWriter, r *http.Request, ws, id pgtype.UUID) {
	d, err := a.Q.SeeyonGetWorkflow(r.Context(), db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: id})
	if err != nil || d.Kind != "template" || d.DeletedAt.Valid {
		WriteError(w, Fail(404, "workflow_not_found"))
		return
	}
	write(w, http.StatusOK, map[string]any{
		"id": d.ID, "name": d.Name, "kind": d.Kind, "version": d.Version, "published": d.Published,
		"existing": true, "panel_chat": true,
		"next_action": "This panel edits the existing template. Read it with workflow get <id> --template and update that draft in place. No instance was created.",
	})
}

// An editing session already has an instance. A create retry resolves to the
// existing document even if the original proposal came from someone else's chat.
func (a *API) servePanelReference(w http.ResponseWriter, r *http.Request, chat, user pgtype.UUID, list bool) bool {
	ctx := r.Context()
	ws, _ := scope(r)
	p, err := a.Q.SeeyonGetWorkflowPanelChat(ctx, db.SeeyonGetWorkflowPanelChatParams{WorkspaceID: ws, ChatSessionID: chat})
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		WriteError(w, err)
		return true
	}
	if list && machine(r) {
		if r.Header.Get("X-Actor-Source") != "task_token" {
			return false
		}
		creator, err := mikaCreator(ctx, a.Q, r, ws)
		if err != nil || creator.ChatSessionID != chat {
			return false
		}
		user = creator.UserID
	}
	c, err := a.Q.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{WorkspaceID: ws, ID: chat})
	if err != nil || c.CreatorID != user {
		WriteError(w, Fail(404, "chat_not_found"))
		return true
	}
	// The chat UI can link back to a template, but agents listing instances
	// should never see it as an execution target.
	if !p.IssueID.Valid && list && machine(r) {
		write(w, http.StatusOK, []map[string]any{})
		return true
	}
	d, err := a.Q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: p.DocumentID})
	if list && d.Kind == "template" && d.DeletedAt.Valid {
		write(w, http.StatusOK, []map[string]any{})
		return true
	}
	if err != nil || d.DeletedAt.Valid || d.IssueID != p.IssueID || !a.allowed(ctx, a.Q, r, d) {
		WriteError(w, Fail(404, "workflow_not_found"))
		return true
	}
	v, err := response(ctx, a.Q, d)
	if err != nil {
		WriteError(w, err)
		return true
	}
	v["panel_chat"] = true
	if list {
		write(w, http.StatusOK, []map[string]any{v})
	} else {
		v["existing"] = true
		if d.Kind == "reference" {
			v["next_action"] = "This chat edits the current parent workflow. Read it and update this instance in place, keeping existing issue links."
		}
		write(w, http.StatusOK, v)
	}
	return true
}
