package workflows

import (
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A contributing child must not inherit the status controls of its ancestor.
func (a *API) NodeStatusContexts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ws, _ := scope(r)
	var input struct {
		IssueIDs []string `json:"issue_ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&input); err != nil || len(input.IssueIDs) > 200 {
		WriteError(w, Fail(400, "invalid_body"))
		return
	}
	ids := make([]pgtype.UUID, 0, len(input.IssueIDs))
	for _, raw := range input.IssueIDs {
		id := uid(raw)
		if !id.Valid {
			WriteError(w, Fail(400, "invalid_issue_id"))
			return
		}
		ids = append(ids, id)
	}
	rows, err := a.Q.SeeyonWorkflowStatusContexts(ctx, db.SeeyonWorkflowStatusContextsParams{WorkspaceID: ws, IssueIds: ids})
	if err != nil {
		WriteError(w, err)
		return
	}
	visible := make(map[pgtype.UUID]bool)
	result := make([]db.SeeyonWorkflowStatusContextsRow, 0, len(rows))
	for _, row := range rows {
		if _, known := visible[row.DocumentID]; !known {
			d, err := a.Q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: row.DocumentID, WorkspaceID: ws})
			if err != nil {
				WriteError(w, err)
				return
			}
			visible[row.DocumentID] = a.allowed(ctx, a.Q, readRequest(r), d)
		}
		if visible[row.DocumentID] {
			result = append(result, row)
		}
	}
	write(w, http.StatusOK, result)
}
