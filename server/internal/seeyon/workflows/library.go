package workflows

import (
	"net/http"

	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (a *API) Library(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ws, user := scope(r)
	member, ok := middleware.MemberFromContext(ctx)
	if !ok || machine(r) || member.WorkspaceID != ws || member.UserID != user {
		WriteError(w, Fail(http.StatusForbidden, "workflow_control_forbidden"))
		return
	}
	query := r.URL.Query()
	view := query.Get("view")
	if view == "" {
		view = "runs"
	}
	template, before := uid(query.Get("template")), uid(query.Get("before"))
	if (view != "runs" && view != "mine" && view != "completed" && view != "decisions" && view != "assigned") || (query.Get("template") != "" && !template.Valid) || (query.Get("before") != "" && !before.Valid) {
		WriteError(w, Fail(http.StatusBadRequest, "invalid_body"))
		return
	}
	const pageSize = 30
	hidden, err := hiddenProjects(ctx, a.Q, ws, user)
	if err != nil {
		WriteError(w, err)
		return
	}
	rows, err := a.Q.SeeyonListWorkflowLibraryIssues(ctx, db.SeeyonListWorkflowLibraryIssuesParams{
		HiddenProjectIds: hidden.Param(), WorkspaceID: ws, MemberID: user, ViewName: view, TemplateID: template, BeforeID: before, PageSize: pageSize + 1,
	})
	if err != nil {
		WriteError(w, err)
		return
	}
	var next string
	if len(rows) > pageSize {
		rows = rows[:pageSize]
		next = str(rows[pageSize-1].IssueID)
	}
	if rows == nil {
		rows = []db.SeeyonListWorkflowLibraryIssuesRow{}
	}
	write(w, http.StatusOK, map[string]any{"items": rows, "next": next})
}
