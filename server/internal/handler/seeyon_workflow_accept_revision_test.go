package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type workflowRevisionExecutor func(context.Context, workflows.WorkflowOperation) (workflows.WorkflowOperationResult, error)

func (f workflowRevisionExecutor) ExecuteWorkflowOperation(ctx context.Context, op workflows.WorkflowOperation) (workflows.WorkflowOperationResult, error) {
	return f(ctx, op)
}

func TestWorkflowAcceptanceCoreRevisionConflictBecomesSupersededReceipt(t *testing.T) {
	op := setupManagedReview(t)
	ctx := context.Background()
	coreConflict := false
	acceptCalls := 0
	executor := workflowRevisionExecutor(func(ctx context.Context, intent workflows.WorkflowOperation) (workflows.WorkflowOperationResult, error) {
		if intent.Kind != workflows.OperationAccept {
			return workflows.WorkflowOperationResult{IssueID: intent.IssueID}, nil
		}
		acceptCalls++
		return workflows.ExecuteNativeIssueOperation(ctx, testHandler.Queries, intent, func(ctx context.Context, actual workflows.WorkflowOperation, method, id string, body any, action string) (json.RawMessage, error) {
			// A real native edit commits after the adapter's read and before its PATCH.
			testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest(http.MethodPatch, "/api/issues/"+id, map[string]any{"description": "Concurrent delivery edit"}), "id", id)).Want(200)
			raw, err := testHandler.workflowRequest(ctx, actual, method, id, body, testHandler.UpdateIssue)
			var failure *workflows.Failure
			coreConflict = errors.As(err, &failure) && failure.Status == 409 && failure.ErrorCode == "revision_conflict"
			return raw, err
		})
	})
	orchestrator := &workflows.Orchestrator{Q: testHandler.Queries, TX: testHandler.TxStarter, Executor: executor}
	before, err := orchestrator.Status(ctx, op.WorkspaceID, op.DocumentID)
	if err != nil {
		t.Fatal(err)
	}
	issue, err := testHandler.Queries.GetIssue(ctx, op.IssueID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orchestrator.Accept(ctx, op.WorkspaceID, op.DocumentID, op.OriginatorID, before.Version, op.NodeID, op.Round, issue.Revision); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := orchestrator.Reconcile(ctx, op.WorkspaceID, op.DocumentID); err != nil {
			t.Fatal(err)
		}
	}
	if !coreConflict || acceptCalls != 1 {
		t.Fatalf("core conflict=%t accept calls=%d", coreConflict, acceptCalls)
	}
	var state, reason string
	var attempts int
	if err := testPool.QueryRow(ctx, "SELECT state,error,attempts FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='accept'", op.DocumentID).Scan(&state, &reason, &attempts); err != nil {
		t.Fatal(err)
	}
	if state != "superseded" || reason != "workflow_acceptance_stale" || attempts != 1 {
		t.Fatalf("accept receipt=%s/%s/%d", state, reason, attempts)
	}
	current, err := testHandler.Queries.GetIssue(ctx, op.IssueID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Status != "in_review" || current.Description.String != "Concurrent delivery edit" {
		t.Fatalf("stale acceptance overwrote edit: %s/%s", current.Status, current.Description.String)
	}
}
