package workflows

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcheck"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// CompletionCheckReference selects an optional follow-up, not an authorization
// gate. TaskContext must have hydrated the reference before this is called.
func CompletionCheckReference(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, humanComment bool) (string, error) {
	if !humanComment && !task.ChatSessionID.Valid {
		return "", nil
	}
	agent, err := q.GetAgent(ctx, task.AgentID)
	if err != nil {
		return "", err
	}
	if agent.SystemKey.String != "mika" {
		return "", nil
	}
	doc, err := q.SeeyonGetWorkflowSnapshotDocument(ctx, task.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if doc.DeletedAt.Valid || !taskMayParticipate(ctx, q, task.ID, doc) {
		return "", nil
	}
	if !doc.OrchestrationRequired {
		if _, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: doc.WorkspaceID, DocumentID: doc.ID}); errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		} else if err != nil {
			return "", err
		}
	}
	return str(doc.ID), nil
}

// CompletionProposal follows only the output recorded by this task's own
// applied Mika proposal. An unrelated chat, draft or template has no marker.
func (a *API) CompletionProposal(w http.ResponseWriter, r *http.Request) {
	ws, _ := scope(r)
	ref := ""
	if r.Header.Get("X-Actor-Source") == "task_token" {
		snap, err := a.Q.SeeyonGetWorkflowTaskSnapshot(r.Context(), uid(r.Header.Get("X-Task-ID")))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, err)
			return
		}
		if err == nil && snap.WorkspaceID == ws && !snap.DocumentID.Valid && snap.ProposalDocumentID.Valid && snap.ProposalRevision.Valid {
			d, err := a.Q.SeeyonGetWorkflow(r.Context(), db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: snap.ProposalDocumentID})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				WriteError(w, err)
				return
			}
			if err == nil && d.Kind == "reference" && !d.DeletedAt.Valid && a.allowed(r.Context(), a.Q, r, d) {
				ref = str(d.ID)
			}
		}
	}
	write(w, http.StatusOK, map[string]string{"reference_id": ref})
}

// Called after the normal reference read checks. Only the authenticated task's
// operation summaries may be returned, never a task ID from the query string.
func writeTaskReadback(w http.ResponseWriter, r *http.Request, q *db.Queries, d db.SeeyonWorkflowDocument, status ExecutionStatus) {
	task := uid(r.Header.Get("X-Task-ID"))
	rows, err := q.SeeyonTaskWorkflowReceipts(r.Context(), db.SeeyonTaskWorkflowReceiptsParams{WorkspaceID: d.WorkspaceID, DocumentID: d.ID, TaskID: task})
	if err != nil {
		WriteError(w, err)
		return
	}
	out := workflowcheck.Readback{TaskID: str(task), Reference: str(d.ID), State: status.State}
	labels := map[string]string{}
	for _, f := range status.IssueFacts {
		labels[str(f.ID)], _ = f.Identifier.(string)
	}
	for _, n := range status.Nodes {
		state := n.State
		if state == NodeReleased && n.DependencyAccepted {
			state = NodeAccepted
		}
		out.Nodes = append(out.Nodes, workflowcheck.Node{
			ID: n.NodeID, Issue: n.IssueID, Identifier: labels[n.IssueID], Round: n.Round, State: state,
			Pending:    n.Reason == ReasonAcceptancePending || len(n.PendingReworkRequests) > 0,
			Reviewable: stringIn(n.AllowedActions, OperationAccept) || stringIn(n.AllowedActions, "advance"),
		})
	}
	for _, row := range rows {
		out.Receipts = append(out.Receipts, workflowcheck.Operation{Node: row.NodeID, Round: row.Round, State: row.State, Kind: row.Kind, Amendment: row.Amendment == "true"})
	}
	write(w, http.StatusOK, out)
}
