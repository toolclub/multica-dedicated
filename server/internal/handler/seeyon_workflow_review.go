package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	inboxwriter "github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A review registration owns one operation-lock connection while the native
// wakeup handler uses another. Limit these adapters before opening the outer
// transaction so concurrent reviews cannot exhaust the shared connection pool.
var workflowReviewGate = make(chan struct{}, 1)

// NotifyWorkflowReview registers a durable native wakeup. A stable marker and
// advisory lock recover the native commit even if the operation response is lost.
func (h *Handler) NotifyWorkflowReview(ctx context.Context, op workflows.WorkflowOperation) (workflows.WorkflowOperationResult, error) {
	result := workflows.WorkflowOperationResult{IssueID: op.IssueID}
	document, err := h.Queries.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: op.WorkspaceID, ID: op.DocumentID})
	if err != nil {
		return result, err
	}
	if !document.IssueID.Valid || document.IssueID != op.ParentIssueID || document.DeletedAt.Valid {
		return result, workflows.Fail(409, "workflow_binding_changed")
	}
	if err := workflows.ValidateOrchestrationProject(ctx, h.Queries, op.WorkspaceID, document.ProjectID); err != nil {
		return result, err
	}
	parent, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: op.WorkspaceID, ID: document.IssueID})
	if err != nil {
		return result, err
	}
	coordinator, err := workflows.ResolveCoordinator(ctx, h.Queries, document)
	if err != nil {
		return result, err
	}
	node, err := h.Queries.SeeyonGetWorkflowExecutionNodeForIssue(ctx, db.SeeyonGetWorkflowExecutionNodeForIssueParams{WorkspaceID: op.WorkspaceID, IssueID: op.IssueID})
	if err != nil {
		return result, err
	}
	if node.DocumentID != op.DocumentID || node.NodeID != op.NodeID || node.Round != op.Round {
		return result, workflows.Fail(409, "workflow_stale_round")
	}
	if op.DispatchEpoch < 1 || node.DispatchEpoch != op.DispatchEpoch {
		return result, workflows.Fail(409, "workflow_stale_dispatch")
	}
	if node.State != "review" {
		return result, nil
	}
	marker := workflows.ReviewWakeupMarker(op)
	select {
	case workflowReviewGate <- struct{}{}:
		defer func() { <-workflowReviewGate }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	if err := q.SeeyonLockWorkflowCreation(ctx, marker); err != nil {
		return result, err
	}
	if coordinator.Type == "member" {
		if _, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{WorkspaceID: op.WorkspaceID, ID: parent.ID}); err != nil {
			return result, err
		}
		current, _, err := workflows.LockReviewNotification(ctx, q, op)
		if err != nil {
			return result, err
		}
		if current.Type != "member" || current.ID != coordinator.ID {
			return result, workflows.Fail(409, "workflow_binding_changed")
		}

		notificationID := pgtype.UUID{Bytes: [16]byte(uuid.NewSHA1(uuid.NameSpaceOID, []byte("workflow-review:"+uuidToString(op.DocumentID)+":"+op.Key))), Valid: true}
		if _, err := q.GetInboxItemInWorkspace(ctx, db.GetInboxItemInWorkspaceParams{ID: notificationID, WorkspaceID: op.WorkspaceID}); err == nil {
			return result, tx.Commit(ctx)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return result, err
		}
		details, _ := json.Marshal(map[string]any{"workflow_id": uuidToString(op.DocumentID), "node_id": op.NodeID, "round": op.Round, "operation_key": op.Key, "child_issue_id": uuidToString(op.IssueID)})
		var pending inboxwriter.Deferred
		_, _, err = inboxwriter.Deliver(ctx, q, &pending, inboxwriter.Notification{Params: db.CreateInboxItemParams{ID: notificationID, WorkspaceID: op.WorkspaceID, RecipientType: "member", RecipientID: coordinator.ID, Type: "workflow_review", Severity: "info", IssueID: op.IssueID, Title: op.Node.Title, Body: pgtype.Text{String: workflows.ReviewWakeupInstruction(op), Valid: true}, ActorType: pgtype.Text{String: "system", Valid: true}, Details: details}})
		if err != nil {
			return result, err
		}
		if err = tx.Commit(ctx); err != nil {
			return result, err
		}
		pending.Flush(h.Bus)
		return result, nil
	}
	existing, err := q.ListIssueWakeups(ctx, db.ListIssueWakeupsParams{WorkspaceID: op.WorkspaceID, IssueID: parent.ID, AgentIds: []pgtype.UUID{coordinator.ID}})
	if err != nil {
		return result, err
	}
	for _, rule := range existing {
		if strings.HasPrefix(rule.Instruction, marker+"\n") {
			// Include consumed or disabled rules: retries must not rearm them.
			return result, tx.Commit(ctx)
		}
	}
	instruction := workflows.ReviewWakeupInstruction(op)
	condition := map[string]any{"type": "other_issue", "issue_id": uuidToString(op.IssueID), "state": "in_review"}
	body := map[string]any{"agent_id": uuidToString(coordinator.ID), "kind": "event", "mode": "once", "condition": condition, "instruction": instruction, "expires_in_seconds": 259200, "on_timeout": "end"}
	// Only the operation lock is held here. The native handler owns its own
	// transaction, membership/invocation checks and persisted rule lifecycle.
	raw, err := h.workflowRequest(ctx, op, http.MethodPost, uuidToString(parent.ID), body, h.CreateIssueWakeup)
	if err != nil {
		return result, err
	}
	var registered struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &registered); err != nil || registered.ID == "" {
		return result, workflows.Fail(500, "workflow_review_wakeup_invalid")
	}
	return result, tx.Commit(ctx)
}
