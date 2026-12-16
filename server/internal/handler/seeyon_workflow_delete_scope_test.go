package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestWorkflowNestedIssueDeletePreservesNativeActorAndDispatchScope(t *testing.T) {
	op := setupManagedReview(t)
	ctx := context.Background()
	parent, err := testHandler.Queries.GetIssue(ctx, op.ParentIssueID)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := testHandler.Queries.GetAgent(ctx, parent.AssigneeID)
	if err != nil {
		t.Fatal(err)
	}
	squad := dbfx.Squad(t, "Nested delete squad", uuidToString(agent.ID))
	otherIssue := dbfx.Issue(t, "Other managed branch", testutil.Cols{"parent_issue_id": uuidToString(op.ParentIssueID), "project_id": uuidToString(op.ProjectID), "assignee_type": "agent", "assignee_id": uuidToString(agent.ID)})
	ordinary := dbfx.Issue(t, "Ordinary unrelated source")
	graph := workflows.Graph{Nodes: []workflows.Node{op.Node, {ID: "other", Title: "Other", Assignee: &workflows.Assignee{Type: "agent", ID: uuidToString(agent.ID)}, IssueID: otherIssue}}, Edges: []workflows.Edge{}}
	graph.Nodes[0].Assignee = &workflows.Assignee{Type: "squad", ID: squad}
	raw, _ := json.Marshal(graph)
	dbfx.Exec(t, "UPDATE issue SET assignee_type='squad',assignee_id=$2 WHERE id=$1", op.IssueID, squad)
	dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", op.DocumentID, raw, workflows.SemanticPlanHash(op.ProjectID, graph))
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", op.DocumentID, raw)
	dbfx.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1 AND revision=1", op.DocumentID, raw)
	if _, err := testHandler.Queries.SeeyonPutWorkflowExecutionNode(ctx, db.SeeyonPutWorkflowExecutionNodeParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: "other", IssueID: parseUUID(otherIssue), State: workflows.NodeRunning, Round: 1, DispatchEpoch: 1, InputRounds: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
	h := *testHandler
	h.Bus = events.New()
	var deleted []events.Event
	h.Bus.Subscribe(protocol.EventIssueDeleted, func(event events.Event) { deleted = append(deleted, event) })
	router := chi.NewRouter()
	router.Use(middleware.Auth(h.Queries, nil, nil))
	router.Use(middleware.RequireWorkspaceMember(h.Queries))
	router.Delete("/api/issues/{id}", h.DeleteIssue)
	for i, kind := range []string{"current", "different_node", "ordinary_unbound", "stale_epoch"} {
		t.Run(kind, func(t *testing.T) {
			sourceIssue := uuidToString(op.IssueID)
			node := op.NodeID
			if kind == "different_node" {
				sourceIssue = otherIssue
				node = "other"
			}
			if kind == "ordinary_unbound" {
				sourceIssue = ordinary
			}
			cols := testutil.Cols{"issue_id": sourceIssue, "runtime_id": uuidToString(agent.RuntimeID), "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID}
			if kind == "current" || kind == "stale_epoch" {
				cols["squad_id"] = squad
				cols["is_leader_task"] = true
			}
			source := dbfx.Task(t, uuidToString(agent.ID), cols)
			if kind != "ordinary_unbound" {
				if err := h.Queries.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: parseUUID(source), WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: node, Round: 1, DispatchEpoch: 1}); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "stale_epoch" {
				dbfx.Exec(t, "UPDATE seeyon_workflow_node SET dispatch_epoch=2 WHERE document_id=$1 AND node_id=$2", op.DocumentID, op.NodeID)
			}
			token := fmt.Sprintf("mat_nested_delete_%d_%d", time.Now().UnixNano(), i)
			if _, err := h.Queries.CreateTaskToken(ctx, db.CreateTaskTokenParams{TokenHash: auth.HashToken(token), TaskID: parseUUID(source), AgentID: agent.ID, WorkspaceID: op.WorkspaceID, UserID: parseUUID(testUserID), ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM task_token WHERE task_id=$1", source) })
			delegated := dbfx.Issue(t, "Internal delegated issue", testutil.Cols{"creator_type": "agent", "creator_id": uuidToString(agent.ID), "parent_issue_id": uuidToString(op.IssueID), "project_id": uuidToString(op.ProjectID)})
			request := httptest.NewRequest(http.MethodDelete, "/api/issues/"+delegated, nil)
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("X-Workspace-ID", testWorkspaceID)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if kind == "current" {
				if response.Code != 204 {
					t.Fatalf("current squad leader rejected: %d/%s", response.Code, response.Body.String())
				}
				if len(deleted) != 1 || deleted[0].ActorType != "agent" || deleted[0].ActorID != uuidToString(agent.ID) {
					t.Fatalf("native delete actor changed: %+v", deleted)
				}
			} else {
				if response.Code != 409 {
					t.Fatalf("invalid task scope accepted: %d/%s", response.Code, response.Body.String())
				}
				if strings.Contains(response.Body.String(), "workflow_parent_only_edit") {
					t.Fatal("descendant deletion incorrectly required parent coordinator")
				}
				if _, err := h.Queries.GetIssue(ctx, parseUUID(delegated)); err != nil {
					t.Fatalf("refused delete removed Issue: %v", err)
				}
			}
		})
	}
}
