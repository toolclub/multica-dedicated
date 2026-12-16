package service

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// createWorkflowBoundTask keeps the task and its immutable workflow round in
// one transaction. The feature guard is a no-op for ordinary issue tasks.
func (s *TaskService) createWorkflowBoundTask(ctx context.Context, p db.CreateAgentTaskParams) (db.AgentTaskQueue, error) {
	var task db.AgentTaskQueue
	err := s.runInTx(ctx, func(q *db.Queries) error {
		var err error
		task, err = workflows.CreateManagedAgentTask(ctx, q, p)
		return err
	})
	return task, err
}

type issueRerun struct {
	fresh    bool
	replaced int
}

// Only unstarted work in the same thread may be replaced. Settle its
// receipts and carry pending assignment notes into the new run atomically.
func (s *TaskService) replacePendingRerun(ctx context.Context, q *db.Queries, params *db.CreateAgentTaskParams) ([]db.AgentTaskQueue, error) {
	// Take the insert's owner locks before updating queue rows, as teardown does.
	owners, err := q.SeeyonLockWorkflowTaskOwners(ctx, db.SeeyonLockWorkflowTaskOwnersParams{
		AgentID: params.AgentID, IssueID: params.IssueID, RuntimeID: params.RuntimeID,
	})
	if err != nil {
		return nil, err
	}
	if !owners {
		return nil, pgx.ErrNoRows
	}
	cancelled, err := s.cancelWorkflowRerunPending(ctx, q, db.CancelPendingTasksByIssueAndAgentInThreadParams{
		ThreadCommentID: params.TriggerCommentID, IssueID: params.IssueID, AgentID: params.AgentID,
	}, params.RerunOfTaskID)
	if err != nil || len(cancelled) == 0 {
		return nil, err
	}
	if err := SettleTerminalTaskState(ctx, q, cancelled...); err != nil {
		return nil, err
	}
	if !params.TriggerCommentID.Valid {
		sort.Slice(cancelled, func(i, j int) bool {
			return cancelled[i].CreatedAt.Time.Before(cancelled[j].CreatedAt.Time)
		})
		var notes []string
		for _, previous := range cancelled {
			if previous.HandoffNote.Valid && previous.HandoffNote.String != "" {
				notes = append(notes, previous.HandoffNote.String)
			}
		}
		if len(notes) > 0 {
			params.HandoffNote = pgtype.Text{String: strings.Join(notes, "\n\n"), Valid: true}
		}
	}
	return cancelled, nil
}

func (s *TaskService) cancelWorkflowRerunPending(ctx context.Context, q *db.Queries, p db.CancelPendingTasksByIssueAndAgentInThreadParams, source pgtype.UUID) ([]db.AgentTaskQueue, error) {
	if source.Valid {
		_, err := q.SeeyonGetWorkflowRun(ctx, source)
		if err == nil {
			return q.SeeyonCancelPendingWorkflowRerunTasks(ctx, db.SeeyonCancelPendingWorkflowRerunTasksParams{IssueID: p.IssueID, AgentID: p.AgentID, ThreadCommentID: p.ThreadCommentID, SourceTaskID: source})
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	return q.CancelPendingTasksByIssueAndAgentInThread(ctx, p)
}

func (s *TaskService) updateWorkflowDerivedIssueStatus(ctx context.Context, p db.UpdateIssueStatusParams) (db.Issue, error) {
	var issue db.Issue
	err := s.runInTx(ctx, func(q *db.Queries) error {
		var err error
		issue, err = workflows.UpdateDerivedIssueStatus(ctx, q, p)
		return err
	})
	return issue, err
}
