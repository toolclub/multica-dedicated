package workflows

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func capturePlanSnapshot(ctx context.Context, q *db.Queries, task pgtype.UUID, d db.SeeyonWorkflowDocument, rev db.SeeyonWorkflowRevision) (db.SeeyonWorkflowTaskSnapshot, error) {
	g, err := DecodeGraph(rev.Graph)
	if err != nil {
		return db.SeeyonWorkflowTaskSnapshot{}, err
	}
	return q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{
		TaskID: task, DocumentID: d.ID, Revision: rev.Revision, Text: rev.Text, WorkspaceID: d.WorkspaceID,
		RequirementStart: d.RequirementStart,
		ProposalRevision: pgtype.Int4{Int32: rev.Revision, Valid: true},
		ProposalPlanHash: pgtype.Text{String: SemanticPlanHash(d.ProjectID, g), Valid: true},
	})
}

func recordAppliedProposal(ctx context.Context, q *db.Queries, r *http.Request, d db.SeeyonWorkflowDocument, g Graph, revision int32) (string, error) {
	if r.Header.Get("X-Actor-Source") != "task_token" || !d.ChatSessionID.Valid {
		return "", nil
	}
	task, err := q.GetAgentTask(ctx, uid(r.Header.Get("X-Task-ID")))
	if err != nil {
		return "", err
	}
	// Issue-based coordination may keep a historical chat link. Its output
	// must not become a proposal in that chat.
	if task.ChatSessionID != d.ChatSessionID {
		return "", nil
	}
	hash := SemanticPlanHash(d.ProjectID, g)
	count, err := q.SeeyonRecordWorkflowProposal(ctx, db.SeeyonRecordWorkflowProposalParams{
		WorkspaceID: d.WorkspaceID, DocumentID: d.ID, ChatSessionID: d.ChatSessionID, TaskID: task.ID,
		Revision: pgtype.Int4{Int32: revision, Valid: true}, PlanHash: pgtype.Text{String: hash, Valid: true},
	})
	if err != nil || count > 0 {
		return "", err
	}
	count, err = q.SeeyonRecordNewMikaWorkflowProposal(ctx, db.SeeyonRecordNewMikaWorkflowProposalParams{
		WorkspaceID: d.WorkspaceID, DocumentID: d.ID, ChatSessionID: d.ChatSessionID, TaskID: task.ID,
		Revision: revision, PlanHash: hash,
	})
	if err != nil {
		return "", err
	}
	if count == 0 {
		return "", Fail(409, "workflow_confirmation_stale")
	}
	return "```mermaid\n" + RenderMermaid(g) + "```", nil
}
