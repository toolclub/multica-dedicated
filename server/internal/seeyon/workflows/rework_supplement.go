package workflows

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type workflowSupplementSender interface {
	CanSupplementWorkflowRun(context.Context, pgtype.UUID, pgtype.UUID, pgtype.UUID) bool
	NotifyWorkflowSupplement(string, string)
}

// The operation records the exact attempt. Only a native provider ACK changes
// the projected outcome to delivered. The WebSocket hint carries no content.
type reworkSupplement struct {
	TaskID    string `json:"delivery_task_id"`
	CommentID string `json:"delivery_comment_id,omitempty"`
	runtimeID string
	sender    workflowSupplementSender
}

func (s *reworkSupplement) enqueue(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNode, user pgtype.UUID, reason string) error {
	if !n.RunID.Valid || !n.IssueID.Valid {
		return nil
	}
	run, err := q.SeeyonLatestWorkflowNodeRun(ctx, db.SeeyonLatestWorkflowNodeRunParams{
		WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch, PrimaryRunID: n.RunID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		s.TaskID = str(n.RunID)
		return nil
	}
	if err != nil {
		return err
	}
	target, err := q.SeeyonLockReworkDeliveryTarget(ctx, db.SeeyonLockReworkDeliveryTargetParams{TaskID: run.ID, WorkspaceID: n.WorkspaceID, IssueID: n.IssueID})
	if errors.Is(err, pgx.ErrNoRows) {
		s.TaskID = str(run.ID)
		return nil
	}
	if err != nil {
		return err
	}
	if target.Status == "queued" {
		return nil
	}
	s.TaskID = str(run.ID)
	if n.State != NodeRunning || (target.Status != "dispatched" && target.Status != "waiting_local_directory" && target.Status != "running") {
		return nil
	}
	if s.sender == nil || !s.sender.CanSupplementWorkflowRun(ctx, n.WorkspaceID, target.AgentID, user) {
		return nil
	}
	actor := stampOperationActor(ctx, WorkflowOperation{OriginatorID: user})
	params := db.CreateTaskSupplementParams{
		TaskID: run.ID, WorkspaceID: n.WorkspaceID, IssueID: n.IssueID,
		AuthorID: user, ClientRequestID: uid(uuid.NewString()), Content: reason, WorkflowAmendment: true,
	}
	if actor.ActorType == "agent" {
		params.ActorAgentID, params.SourceTaskID = actor.ActorID, actor.SourceTaskID
		// Keep the delegation visible to older daemons and in the comment history.
		params.Content = "[Workflow agent rework update] " + reason
	}
	comment, err := q.CreateTaskSupplement(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	s.CommentID, s.runtimeID = str(comment.ID), str(target.RuntimeID)
	return nil
}

func (s reworkSupplement) notify() {
	if s.runtimeID != "" && s.sender != nil {
		s.sender.NotifyWorkflowSupplement(s.runtimeID, s.TaskID)
	}
}
