package workflows

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type workerReview struct {
	NodeID   string
	Revision int64
}

// An approval reply can release only a delivery completed before the member spoke.
func workerReviewReply(ctx context.Context, q *db.Queries, ws, doc, task pgtype.UUID, facts []db.SeeyonWorkflowExecutionFactsRow) (workerReview, error) {
	eligible := func(f db.SeeyonWorkflowExecutionFactsRow) bool {
		return f.UnsettledRuns-f.SupplementalRuns == 1 && IssueBehavior(f) == "in_review"
	}
	if !slices.ContainsFunc(facts, eligible) {
		return workerReview{}, nil
	}
	reply, err := q.SeeyonWorkflowWorkerReviewReply(ctx, db.SeeyonWorkflowWorkerReviewReplyParams{WorkspaceID: ws, DocumentID: doc, TaskID: task})
	if errors.Is(err, pgx.ErrNoRows) {
		return workerReview{}, nil
	}
	if err != nil {
		return workerReview{}, err
	}
	for _, fact := range facts {
		if fact.ID == reply.IssueID && eligible(fact) {
			return workerReview{NodeID: reply.NodeID, Revision: fact.Revision}, nil
		}
	}
	return workerReview{}, nil
}

func describeReviewFollowup(ctx context.Context, q *db.Queries, ws, doc, task pgtype.UUID, status *ExecutionStatus) error {
	if status.State != ExecutionActive || status.PlanChanged || status.PlanUpdatePending {
		return nil
	}
	reply, err := workerReviewReply(ctx, q, ws, doc, task, status.IssueFacts)
	if err != nil || reply.NodeID == "" {
		return err
	}
	for i := range status.Nodes {
		n := &status.Nodes[i]
		if n.NodeID == reply.NodeID && (n.State == NodeRunning || n.State == NodeReview) {
			n.AllowedActions = append(n.AllowedActions, OperationAccept)
			n.AcceptHint = "The previous delivery is complete. On explicit approval of this version, use accept and read back the node and successor."
			break
		}
	}
	return nil
}
