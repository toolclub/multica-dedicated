package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type WorkflowWaitingRun struct {
	TaskID            string `json:"task_id"`
	NodeID            string `json:"node_id"`
	IssueID           string `json:"issue_id"`
	IssueIdentifier   string `json:"issue_identifier"`
	AgentName         string `json:"agent_name"`
	RuntimeID         string `json:"runtime_id"`
	RuntimeLabel      string `json:"runtime_label"`
	WaitingSince      string `json:"waiting_since"`
	DispatchedAt      string `json:"dispatched_at"`
	CanConfirmStopped bool   `json:"can_confirm_stopped"`
}

type WorkflowConfirmedStop struct {
	TaskID       string `json:"task_id"`
	DispatchedAt string `json:"dispatched_at"`
}

func workflowWaitingRuns(ctx context.Context, q *db.Queries, ws, id pgtype.UUID, row db.SeeyonWorkflowOperation, update workflowPlanUpdate) ([]WorkflowWaitingRun, error) {
	rows, err := q.SeeyonWorkflowWaitingRuns(ctx, db.SeeyonWorkflowWaitingRunsParams{WorkspaceID: ws, DocumentID: id, NodeIds: update.Affected, RequestedAt: row.CreatedAt, RequireStopReceipt: ldapauth.Only()})
	if err != nil {
		return nil, err
	}
	result := make([]WorkflowWaitingRun, 0, len(rows))
	for _, r := range rows {
		item := WorkflowWaitingRun{TaskID: str(r.TaskID), NodeID: r.NodeID, IssueID: str(r.IssueID), IssueIdentifier: r.IssueIdentifier, AgentName: r.AgentName, RuntimeID: str(r.RuntimeID), RuntimeLabel: r.RuntimeLabel, CanConfirmStopped: r.CanConfirmStopped}
		if r.WaitingSince.Valid {
			item.WaitingSince = r.WaitingSince.Time.UTC().Format(time.RFC3339Nano)
		}
		if r.DispatchedAt.Valid {
			item.DispatchedAt = r.DispatchedAt.Time.UTC().Format(time.RFC3339Nano)
		}
		result = append(result, item)
	}
	return result, nil
}

// ConfirmStoppedRuns merges explicit operator attestations into pending recovery.
// The native settlement timestamp is not claimed to be a daemon observation:
// each accepted attestation has a durable, separately attributed audit receipt.
// Timeouts alone never call this method or establish that a process stopped.
func (o *Orchestrator) ConfirmStoppedRuns(ctx context.Context, ws, id, user pgtype.UUID, stops []WorkflowConfirmedStop) error {
	if len(stops) == 0 {
		return nil
	}
	tx, err := o.TX.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	sort.Slice(stops, func(i, j int) bool { return stops[i].TaskID < stops[j].TaskID })
	for _, stop := range stops {
		taskID := uid(stop.TaskID)
		dispatch, parseErr := time.Parse(time.RFC3339Nano, stop.DispatchedAt)
		if !taskID.Valid || parseErr != nil {
			continue
		}
		task, err := q.SeeyonConfirmWorkflowStoppedRun(ctx, db.SeeyonConfirmWorkflowStoppedRunParams{WorkspaceID: ws, DocumentID: id, TaskID: taskID, DispatchedAt: pgtype.Timestamptz{Time: dispatch, Valid: true}})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := q.SeeyonAcknowledgeExecutionStop(ctx, db.SeeyonAcknowledgeExecutionStopParams{WorkspaceID: ws, TaskID: task.ID, RuntimeID: task.RuntimeID, DispatchedAt: task.DispatchedAt}); err != nil {
			return err
		}
		key := "stop_confirmation:" + str(task.ID) + ":" + dispatch.UTC().Format(time.RFC3339Nano)
		payload, err := json.Marshal(operationAudit(ctx, user, map[string]any{"method": "operator_confirmed_stopped", "task_id": str(task.ID), "runtime_id": str(task.RuntimeID), "dispatched_at": dispatch.UTC().Format(time.RFC3339Nano), "plan_hash": execution.PlanHash}))
		if err != nil {
			return err
		}
		if _, err := q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: key, Kind: "stop_confirmation", Payload: payload}); err != nil {
			return err
		}
		if err := q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: key, Result: payload}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
