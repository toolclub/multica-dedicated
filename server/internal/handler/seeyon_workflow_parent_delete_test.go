package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestIncompleteWorkflowParentCannotBeDeleted(t *testing.T) {
	for _, state := range []string{"active", "paused", "released", "released_child_deleted", "paused_child_deleted", "soft_deleted_reference"} {
		for _, actor := range []string{"human", "agent"} {
			for _, batch := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/batch=%t", state, actor, batch), func(t *testing.T) {
					op := setupManagedReview(t)
					ctx := context.Background()
					q := testHandler.Queries
					if state == "soft_deleted_reference" {
						dbfx.Exec(t, "UPDATE seeyon_workflow_document SET deleted_at=now() WHERE id=$1", op.DocumentID)
					}
					childDeleted := state == "released_child_deleted" || state == "paused_child_deleted"
					if state == "released" || childDeleted {
						dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='released' WHERE document_id=$1", op.DocumentID)
					}
					if state == "paused" || state == "paused_child_deleted" {
						dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET state='paused' WHERE document_id=$1", op.DocumentID)
					}
					if childDeleted {
						dbfx.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", op.IssueID)
						req := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+uuidToString(op.IssueID), nil), "id", uuidToString(op.IssueID))
						testutil.Call(t, testHandler.DeleteIssue, req).Want(http.StatusNoContent)
						if dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id=$1 AND parent_issue_id=$2", op.WorkspaceID, op.ParentIssueID) != 0 {
							t.Fatal("fixture still has children")
						}
					}
					ordinary := dbfx.Issue(t, "Unrelated batch item")
					if actor == "agent" {
						dbfx.Exec(t, "UPDATE issue SET creator_type='agent',creator_id=(SELECT assignee_id FROM issue WHERE id=$1) WHERE id=ANY($2::uuid[])", op.ParentIssueID, []pgtype.UUID{op.ParentIssueID, op.IssueID, parseUUID(ordinary)})
					}
					parent, err := q.GetIssue(ctx, op.ParentIssueID)
					if err != nil {
						t.Fatal(err)
					}
					child, err := q.GetIssue(ctx, op.IssueID)
					if !childDeleted && err != nil {
						t.Fatal(err)
					}
					execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID})
					if err != nil {
						t.Fatal(err)
					}
					agent, err := q.GetAgent(ctx, parent.AssigneeID)
					if err != nil {
						t.Fatal(err)
					}
					source := dbfx.Task(t, uuidToString(agent.ID), testutil.Cols{"issue_id": uuidToString(parent.ID), "runtime_id": uuidToString(agent.RuntimeID), "status": "queued", "originator_user_id": testUserID, "accountable_user_id": testUserID})
					var token string
					if actor == "human" {
						token, _ = insertTestPAT(t, time.Now().Add(time.Hour))
					} else {
						token = fmt.Sprintf("mat_parent_delete_%d", time.Now().UnixNano())
						_, err = q.CreateTaskToken(ctx, db.CreateTaskTokenParams{TokenHash: auth.HashToken(token), TaskID: parseUUID(source), AgentID: agent.ID, WorkspaceID: op.WorkspaceID, UserID: parseUUID(testUserID), ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}})
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM task_token WHERE task_id=$1", source) })
					}
					h := *testHandler
					h.Bus = events.New()
					deleted := 0
					h.Bus.Subscribe(protocol.EventIssueDeleted, func(events.Event) { deleted++ })
					router := chi.NewRouter()
					router.Use(middleware.Auth(q, nil, nil))
					router.Use(middleware.RequireWorkspaceMember(q))
					router.Delete("/api/issues/{id}", h.DeleteIssue)
					router.Post("/api/issues/batch-delete", h.BatchDeleteIssues)
					request := testutil.JSONRequest(http.MethodDelete, "/api/issues/"+uuidToString(parent.ID), nil)
					if batch {
						request = testutil.JSONRequest(http.MethodPost, "/api/issues/batch-delete", map[string]any{"issue_ids": []string{ordinary, uuidToString(parent.ID), uuidToString(op.IssueID)}})
					}
					request = testutil.WithHeaders(request, "Authorization", "Bearer "+token, "X-Workspace-ID", testWorkspaceID)
					var response map[string]any
					testutil.Call(t, router.ServeHTTP, request).Want(http.StatusConflict).JSON(&response)
					if response["code"] != "workflow_parent_execution_incomplete" {
						t.Fatal(response)
					}
					afterParent, err := q.GetIssue(ctx, parent.ID)
					if err != nil {
						t.Fatal(err)
					}
					afterChild, err := q.GetIssue(ctx, op.IssueID)
					if childDeleted {
						if !errors.Is(err, pgx.ErrNoRows) {
							t.Fatal("deleted child was recreated", err)
						}
					} else if err != nil {
						t.Fatal(err)
					}
					afterExecution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID})
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(parent, afterParent) || !reflect.DeepEqual(child, afterChild) || !reflect.DeepEqual(execution, afterExecution) || deleted != 0 {
						t.Fatal("rejected deletion changed parent, child, execution, or emitted deletion")
					}
					task, err := q.GetAgentTask(ctx, parseUUID(source))
					if err != nil || task.Status != "queued" {
						t.Fatalf("rejected deletion cancelled source task: %s / %v", task.Status, err)
					}
					if _, err = q.GetIssue(ctx, parseUUID(ordinary)); err != nil {
						t.Fatal("rejected batch deleted unrelated issue", err)
					}
				})
			}
		}
	}
}

func TestWorkflowParentWithoutChildrenAndOrdinaryParentKeepDeleteBehavior(t *testing.T) {
	for _, workflow := range []bool{false, true} {
		t.Run(fmt.Sprintf("workflow=%t", workflow), func(t *testing.T) {
			ctx := context.Background()
			parent := dbfx.Issue(t, "Deletable parent")
			child := ""
			if workflow {
				dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": testWorkspaceID, "kind": "reference", "owner_id": testUserID, "name": "Empty reference", "graph": []byte(`{"nodes":[],"edges":[]}`), "issue_id": parent})
			} else {
				child = dbfx.Issue(t, "Ordinary child", testutil.Cols{"parent_issue_id": parent, "stage": 1})
			}
			req := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+parent, nil), "id", parent)
			testutil.Call(t, testHandler.DeleteIssue, req).Want(http.StatusNoContent)
			if _, err := testHandler.Queries.GetIssue(ctx, parseUUID(parent)); err != pgx.ErrNoRows {
				t.Fatalf("parent remains: %v", err)
			}
			if child != "" {
				remaining, err := testHandler.Queries.GetIssue(ctx, parseUUID(child))
				if err != nil || remaining.ParentIssueID.Valid || remaining.Stage.Valid {
					t.Fatalf("ordinary child was not detached: %+v / %v", remaining, err)
				}
			}
		})
	}
}

func TestWorkflowParentDeleteTransactionRechecksExecution(t *testing.T) {
	op := setupManagedReview(t)
	parent, err := testHandler.Queries.GetIssue(context.Background(), op.ParentIssueID)
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET state='completed' WHERE document_id=$1", op.DocumentID)
	if err := workflows.GuardIssueDelete(context.Background(), testHandler.Queries, parent); err != nil {
		t.Fatal("completed preflight refused", err)
	}
	dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET state='active' WHERE document_id=$1", op.DocumentID)
	_, err = testHandler.deleteIssueAndCollectAttachmentURLs(context.Background(), parent, nil)
	var failure *workflows.Failure
	if !errors.As(err, &failure) || failure.ErrorCode != "workflow_parent_execution_incomplete" {
		t.Fatalf("locked deletion bypassed execution check: %v", err)
	}
}

func TestCompletedWorkflowParentDeleteKeepsCompletion(t *testing.T) {
	for _, actor := range []string{"human", "agent", "queued-agent", "completed-agent"} {
		for _, batch := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/batch=%t", actor, batch), func(t *testing.T) {
				op := setupManagedReview(t)
				ctx := context.Background()
				q := testHandler.Queries
				dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET state='completed' WHERE document_id=$1", op.DocumentID)
				dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='accepted',accepted_issue_revision=1 WHERE document_id=$1", op.DocumentID)
				dbfx.Exec(t, "UPDATE issue SET status='done' WHERE id=ANY($1::uuid[])", []pgtype.UUID{op.ParentIssueID, op.IssueID})
				execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID})
				if err != nil {
					t.Fatal(err)
				}
				parent, err := q.GetIssue(ctx, op.ParentIssueID)
				if err != nil {
					t.Fatal(err)
				}
				var token string
				if actor == "human" {
					token, _ = insertTestPAT(t, time.Now().Add(time.Hour))
				} else {
					agent, err := q.GetAgent(ctx, parent.AssigneeID)
					if err != nil {
						t.Fatal(err)
					}
					dbfx.Exec(t, "UPDATE issue SET creator_type='agent',creator_id=$1 WHERE id=$2", agent.ID, parent.ID)
					sourceStatus := "running"
					if actor == "queued-agent" {
						sourceStatus = "queued"
					} else if actor == "completed-agent" {
						sourceStatus = "completed"
					}
					source := dbfx.Task(t, uuidToString(agent.ID), testutil.Cols{"issue_id": uuidToString(parent.ID), "runtime_id": uuidToString(agent.RuntimeID), "status": sourceStatus, "originator_user_id": testUserID, "accountable_user_id": testUserID})
					token = fmt.Sprintf("mat_completed_parent_delete_%d", time.Now().UnixNano())
					_, err = q.CreateTaskToken(ctx, db.CreateTaskTokenParams{TokenHash: auth.HashToken(token), TaskID: parseUUID(source), AgentID: agent.ID, WorkspaceID: op.WorkspaceID, UserID: parseUUID(testUserID), ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}})
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM task_token WHERE task_id=$1", source) })
				}
				router := chi.NewRouter()
				router.Use(middleware.Auth(q, nil, nil))
				router.Use(middleware.RequireWorkspaceMember(q))
				router.Delete("/api/issues/{id}", testHandler.DeleteIssue)
				router.Post("/api/issues/batch-delete", testHandler.BatchDeleteIssues)
				req := testutil.JSONRequest(http.MethodDelete, "/api/issues/"+uuidToString(parent.ID), nil)
				status := http.StatusNoContent
				if batch {
					req = testutil.JSONRequest(http.MethodPost, "/api/issues/batch-delete", map[string]any{"issue_ids": []string{uuidToString(parent.ID)}})
					status = http.StatusOK
				}
				req = testutil.WithHeaders(req, "Authorization", "Bearer "+token, "X-Workspace-ID", testWorkspaceID)
				if actor == "queued-agent" || actor == "completed-agent" {
					want := http.StatusForbidden
					if actor == "completed-agent" {
						want = http.StatusUnauthorized
					}
					testutil.Call(t, router.ServeHTTP, req).Want(want)
					if _, err := q.GetIssue(ctx, parent.ID); err != nil {
						t.Fatalf("inactive source deleted the completed parent: %v", err)
					}
					return
				}
				testutil.Call(t, router.ServeHTTP, req).Want(status)
				if _, err := q.GetIssue(ctx, parent.ID); !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("completed parent was not deleted: %v", err)
				}
				child, err := q.GetIssue(ctx, op.IssueID)
				if err != nil || child.ParentIssueID.Valid {
					t.Fatalf("completed child did not follow native detach: %+v / %v", child, err)
				}
				after, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID})
				if err != nil || !reflect.DeepEqual(execution, after) {
					t.Fatalf("completed execution changed: %+v / %v", after, err)
				}
			})
		}
	}
}
