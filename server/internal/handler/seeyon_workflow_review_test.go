package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func setupManagedReview(t *testing.T) workflows.WorkflowOperation {
	t.Helper()
	ctx := context.Background()
	agent, _, _, _ := setupDirectChatSession(t, ctx, "Workflow review notification")
	project := dbfx.Project(t, "Review project")
	parent := dbfx.Issue(t, "Review coordinator", testutil.Cols{"status": "todo", "project_id": project, "assignee_type": "agent", "assignee_id": agent})
	child := dbfx.Issue(t, "Review delivery", testutil.Cols{"status": "in_review", "parent_issue_id": parent, "project_id": project, "assignee_type": "member", "assignee_id": testUserID})
	node := workflows.Node{ID: "review-node", Title: "Review the delivery", Description: "Check actual results", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}, IssueID: child, Deliverable: "Verified change", Acceptance: "Required tests pass"}
	graph := workflows.Graph{Nodes: []workflows.Node{node}, Edges: []workflows.Edge{}}
	raw, _ := json.Marshal(graph)
	ref := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": testWorkspaceID, "kind": "reference", "owner_id": testUserID, "name": "Review plan", "graph": raw, "issue_id": parent, "project_id": project, "active_revision": 1})
	dbfx.InsertNoID(t, "seeyon_workflow_revision", testutil.Cols{"document_id": ref, "revision": 1, "name": "Review plan", "graph": raw, "text": "Plan", "created_by": testUserID}, "document_id=$1", ref)
	_, err := testHandler.Queries.SeeyonCreateWorkflowExecution(ctx, db.SeeyonCreateWorkflowExecutionParams{State: workflows.ExecutionActive, WorkspaceID: parseUUID(testWorkspaceID), DocumentID: parseUUID(ref), PlanHash: workflows.SemanticPlanHash(parseUUID(project), graph), Graph: raw, ConfirmedBy: parseUUID(testUserID)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = testHandler.Queries.SeeyonPutWorkflowExecutionNode(ctx, db.SeeyonPutWorkflowExecutionNodeParams{WorkspaceID: parseUUID(testWorkspaceID), DocumentID: parseUUID(ref), NodeID: node.ID, Round: 1, DispatchEpoch: 1, IssueID: parseUUID(child), State: "review", InputRounds: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_run", "seeyon_workflow_operation", "seeyon_workflow_node", "seeyon_workflow_execution"} {
			dbfx.Exec(t, "DELETE FROM "+table+" WHERE document_id=$1", ref)
		}
		cleanupChildDoneIssue(parent)
	})
	return workflows.WorkflowOperation{DispatchEpoch: 1, Kind: "review_notify", Key: "review:test", WorkspaceID: parseUUID(testWorkspaceID), DocumentID: parseUUID(ref), OriginatorID: parseUUID(testUserID), ParentIssueID: parseUUID(parent), ProjectID: parseUUID(project), IssueID: parseUUID(child), NodeID: node.ID, Round: 1, Node: node}
}

func TestSeeyonWorkflowReviewWakeupAlreadyReadyIsDurableAndOnce(t *testing.T) {
	op := setupManagedReview(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := testHandler.NotifyWorkflowReview(ctx, op); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM issue_wakeup WHERE issue_id=$1", op.ParentIssueID); got != 1 {
		t.Fatalf("created %d rules, want 1", got)
	}
	var ruleID, instruction, createdBy string
	if err := testPool.QueryRow(ctx, "SELECT id::text,instruction,created_by::text FROM issue_wakeup WHERE issue_id=$1", op.ParentIssueID).Scan(&ruleID, &instruction, &createdBy); err != nil {
		t.Fatal(err)
	}
	if createdBy != testUserID || !strings.Contains(instruction, "round 1") || !strings.Contains(instruction, "review-node") || !strings.Contains(instruction, "Verified change") {
		t.Fatalf("missing actor/scope/evidence: %s %s", createdBy, instruction)
	}
	// No new Issue status event is emitted: the condition was true before
	// registration, and the native due check must still wake the coordinator.
	wakeups := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	if err := wakeups.TickWorkspaces(ctx, op.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", ruleID); got != 1 {
		t.Fatalf("already-ready review created %d runs, want 1", got)
	}
	// A retried operation or a new plan hash for the same node/round cannot
	// rearm the consumed one-shot, even after the coordinator process restarts.
	op.Key = "review:new-plan-hash"
	op.PlanHash = "new-plan-hash"
	if _, err := testHandler.NotifyWorkflowReview(ctx, op); err != nil {
		t.Fatal(err)
	}
	if err := wakeups.TickWorkspaces(ctx, op.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM issue_wakeup WHERE issue_id=$1", op.ParentIssueID); got != 1 {
		t.Fatalf("retry created %d rules", got)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", ruleID); got != 1 {
		t.Fatalf("retry created %d runs", got)
	}
}

func TestSeeyonWorkflowParentCannotFinishBeforeAcceptanceAndCancelPauses(t *testing.T) {
	op := setupManagedReview(t)
	parentID := uuidToString(op.ParentIssueID)
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest(http.MethodPatch, "/api/issues/"+parentID, map[string]any{"status": "done"}), "id", parentID)).Want(409)
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest(http.MethodPatch, "/api/issues/"+parentID, map[string]any{"status": "cancelled"}), "id", parentID)).Want(200)
	execution, err := testHandler.Queries.SeeyonGetWorkflowExecution(context.Background(), db.SeeyonGetWorkflowExecutionParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID})
	if err != nil || execution.State != "paused" {
		t.Fatalf("parent cancellation did not pause: %+v %v", execution, err)
	}
	// Reopening is explicit, and finishing still requires accepted real work.
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest(http.MethodPatch, "/api/issues/"+parentID, map[string]any{"status": "todo", "suppress_run": true}), "id", parentID)).Want(200)
	dbfx.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", op.IssueID)
	dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='accepted' WHERE document_id=$1 AND node_id=$2", op.DocumentID, op.NodeID)
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest(http.MethodPatch, "/api/issues/"+parentID, map[string]any{"status": "done"}), "id", parentID)).Want(200)
}

func TestSeeyonWorkflowCoordinatorCannotFinishUnconfirmedManualParent(t *testing.T) {
	op := setupManagedReview(t)
	dbfx.Exec(t, "DELETE FROM seeyon_workflow_execution WHERE document_id=$1", uuidToString(op.DocumentID))
	parent, err := testHandler.Queries.GetIssue(context.Background(), op.ParentIssueID)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := testHandler.Queries.GetAgent(context.Background(), parent.AssigneeID)
	if err != nil {
		t.Fatal(err)
	}
	task := dbfx.Task(t, uuidToString(agent.ID), testutil.Cols{"issue_id": uuidToString(parent.ID), "runtime_id": uuidToString(agent.RuntimeID), "originator_user_id": testUserID, "accountable_user_id": testUserID})
	req := withURLParam(newRequest(http.MethodPatch, "/api/issues/"+uuidToString(parent.ID), map[string]any{"status": "done"}), "id", uuidToString(parent.ID))
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", uuidToString(agent.ID))
	req.Header.Set("X-Task-ID", task)
	var failure map[string]any
	testutil.Call(t, testHandler.UpdateIssue, req).Want(409).JSON(&failure)
	if failure["code"] != "workflow_plan_confirmation_required" {
		t.Fatalf("wrong confirmation guard: %v", failure)
	}
}

func TestSeeyonWorkflowReviewNotifiesHumanCoordinatorOnce(t *testing.T) {
	op := setupManagedReview(t)
	ctx := context.Background()
	dbfx.Exec(t, "UPDATE issue SET assignee_type='member',assignee_id=$2 WHERE id=$1", uuidToString(op.ParentIssueID), testUserID)
	op.Node.RequiresConfirmation = true
	for range 2 {
		if _, err := testHandler.NotifyWorkflowReview(ctx, op); err != nil {
			t.Fatal(err)
		}
	}
	if count := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND type='workflow_review'", uuidToString(op.IssueID)); count != 1 {
		t.Fatalf("notifications=%d want 1", count)
	}
	dbfx.Exec(t, "DELETE FROM inbox_item WHERE issue_id=$1 AND type='workflow_review'", uuidToString(op.IssueID))
}

// A review gate affects the coordinator's instructions. Neither a successful
// process nor the review notification itself is a business acceptance.
func TestSeeyonWorkflowReviewGateNotificationMatrix(t *testing.T) {
	for _, role := range []string{"member", "agent"} {
		for _, gate := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/gate=%t", role, gate), func(t *testing.T) {
				op := setupManagedReview(t)
				ctx := context.Background()
				op.Node.RequiresConfirmation = gate
				if role == "member" {
					dbfx.Exec(t, "UPDATE issue SET assignee_type='member',assignee_id=$2 WHERE id=$1", op.ParentIssueID, testUserID)
				}
				for range 2 {
					if _, err := testHandler.NotifyWorkflowReview(ctx, op); err != nil {
						t.Fatal(err)
					}
				}
				var instruction string
				var count int
				var err error
				if role == "member" {
					err = testPool.QueryRow(ctx, "SELECT count(*),max(body) FROM inbox_item WHERE issue_id=$1 AND type='workflow_review'", op.IssueID).Scan(&count, &instruction)
				} else {
					err = testPool.QueryRow(ctx, "SELECT count(*),max(instruction) FROM issue_wakeup WHERE issue_id=$1", op.ParentIssueID).Scan(&count, &instruction)
				}
				if err != nil || count != 1 {
					t.Fatalf("review notifications=%d err=%v", count, err)
				}
				if gate != strings.Contains(instruction, "workspace member's approval of this delivery or explicit request to review it") ||
					gate != strings.Contains(instruction, "If approval or delegation is missing or the delivery changed") ||
					gate == strings.Contains(instruction, "After inspecting the evidence, use the workflow acceptance operation") {
					t.Fatalf("wrong review policy for %s gate=%t: %s", role, gate, instruction)
				}
				n, err := testHandler.Queries.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID})
				if err != nil || n.State != workflows.NodeReview || n.AcceptedIssueRevision > 0 {
					t.Fatal("notification auto-accepted the delivery", n, err)
				}
			})
		}
	}
}

func TestSeeyonWorkflowReviewRechecksEpochInsideActualWriteTransaction(t *testing.T) {
	for _, kind := range []string{"member", "agent"} {
		t.Run(kind, func(t *testing.T) {
			op := setupManagedReview(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if kind == "member" {
				dbfx.Exec(t, "UPDATE issue SET assignee_type='member',assignee_id=$2 WHERE id=$1", uuidToString(op.ParentIssueID), testUserID)
			}
			revoke, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer revoke.Rollback(context.Background())
			q := testHandler.Queries.WithTx(revoke)
			if _, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID}); err != nil {
				t.Fatal(err)
			}
			if _, err := revoke.Exec(ctx, "UPDATE seeyon_workflow_node SET dispatch_epoch=2 WHERE document_id=$1 AND node_id=$2", op.DocumentID, op.NodeID); err != nil {
				t.Fatal(err)
			}
			finished := make(chan error, 1)
			go func() { _, err := testHandler.NotifyWorkflowReview(ctx, op); finished <- err }()
			// Preflight sees epoch 1, then the real write must wait for our revocation.
			for {
				var blocked bool
				if err := testPool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1::integer=ANY(pg_blocking_pids(pid)))", int32(revoke.Conn().PgConn().PID())).Scan(&blocked); err != nil {
					t.Fatal(err)
				}
				if blocked {
					break
				}
				select {
				case err := <-finished:
					t.Fatalf("notification bypassed its write lock: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(10 * time.Millisecond):
				}
			}
			if err := revoke.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-finished:
				var failure *workflows.Failure
				if !errors.As(err, &failure) || failure.ErrorCode != "workflow_stale_dispatch" {
					t.Fatalf("old notice=%v", err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND type='workflow_review'", op.IssueID); n != 0 {
				t.Fatalf("stale member notices=%d", n)
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM issue_wakeup WHERE issue_id=$1", op.ParentIssueID); n != 0 {
				t.Fatalf("stale native wakeups=%d", n)
			}
		})
	}
}

func TestSeeyonWorkflowDoneDeliveryWaitingForReviewWakesCoordinator(t *testing.T) {
	op := setupManagedReview(t)
	ctx := context.Background()
	dbfx.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", op.IssueID)
	if _, err := testHandler.NotifyWorkflowReview(ctx, op); err != nil {
		t.Fatal(err)
	}
	var id, state string
	if err := testPool.QueryRow(ctx, "SELECT id::text,condition->>'state' FROM issue_wakeup WHERE issue_id=$1", op.ParentIssueID).Scan(&id, &state); err != nil {
		t.Fatal(err)
	}
	if state != "done" {
		t.Fatalf("done delivery waits for %s", state)
	}
	wakeups := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	if err := wakeups.TickWorkspaces(ctx, op.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if count := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", id); count != 1 {
		t.Fatalf("done review woke %d coordinator runs", count)
	}
	if _, err := testHandler.NotifyWorkflowReview(ctx, op); err != nil {
		t.Fatal(err)
	}
	if count := dbfx.Count(t, "SELECT count(*) FROM issue_wakeup WHERE issue_id=$1", op.ParentIssueID); count != 1 {
		t.Fatalf("current receipt duplicated: %d", count)
	}
	dbfx.Exec(t, "UPDATE seeyon_workflow_node SET dispatch_epoch=2 WHERE document_id=$1 AND node_id=$2", op.DocumentID, op.NodeID)
	op.DispatchEpoch = 2
	op.Key = "review:next-dispatch"
	if _, err := testHandler.NotifyWorkflowReview(ctx, op); err != nil {
		t.Fatal(err)
	}
	if count := dbfx.Count(t, "SELECT count(*) FROM issue_wakeup WHERE issue_id=$1", op.ParentIssueID); count != 2 {
		t.Fatalf("new dispatch swallowed by old receipt: %d", count)
	}
}
