package workflows

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func findPanelChat(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, member, agent pgtype.UUID) (db.ChatSession, error) {
	if d.Kind != "reference" || !d.IssueID.Valid || d.DeletedAt.Valid || !d.ActiveRevision.Valid {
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
	if !agent.Valid || machine(r) || !member.Valid || !d.ID.Valid || !a.allowed(r.Context(), a.Q, r, d) {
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
func CreatePanelChat(ctx context.Context, q *db.Queries, params db.CreateChatSessionParams, reference pgtype.UUID) (db.ChatSession, error) {
	d, err := q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: params.WorkspaceID, ID: reference})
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

// Freeze the active revision for this turn. Never bind the panel as the
// original chat, apply an editor draft, or manufacture a plan confirmation.
func capturePanel(ctx context.Context, q *db.Queries, p db.SeeyonWorkflowPanelChat, d db.SeeyonWorkflowDocument, chat, task pgtype.UUID) (db.SeeyonWorkflowTaskSnapshot, error) {
	if d.Kind != "reference" || d.DeletedAt.Valid || !d.ActiveRevision.Valid ||
		d.ID != p.DocumentID || d.WorkspaceID != p.WorkspaceID || d.IssueID != p.IssueID || chat != p.ChatSessionID || !task.Valid {
		return db.SeeyonWorkflowTaskSnapshot{}, Fail(404, "workflow_not_found")
	}
	rev, err := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
	if err != nil {
		return db.SeeyonWorkflowTaskSnapshot{}, err
	}
	return capturePlanSnapshot(ctx, q, task, d, rev)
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
	d, err := a.Q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: p.DocumentID})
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
		v["next_action"] = "This chat edits the current parent workflow. Read it and update this instance in place, keeping existing issue links."
		write(w, http.StatusOK, v)
	}
	return true
}
