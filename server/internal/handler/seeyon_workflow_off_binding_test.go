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
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestDisabledLegacyAutomaticBindingsRejectAndRollBackNativeIssueCreation(t *testing.T) {
	for _, childBinding := range []bool{false, true} {
		t.Run(fmt.Sprint(childBinding), func(t *testing.T) {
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
			for _, table := range []string{"seeyon_workflow_node", "seeyon_workflow_execution"} {
				dbfx.Exec(t, "DELETE FROM "+table+" WHERE document_id=$1", op.DocumentID)
			}
			op.Node.IssueID = ""
			graph := workflows.Graph{Nodes: []workflows.Node{op.Node}, Edges: []workflows.Edge{}}
			raw, _ := json.Marshal(graph)
			dbfx.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2,orchestration_required=false WHERE id=$1", op.DocumentID, raw)
			dbfx.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1 AND revision=1", op.DocumentID, raw)
			sourceCols := testutil.Cols{"runtime_id": uuidToString(agent.RuntimeID), "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID}
			if childBinding {
				sourceCols["issue_id"] = uuidToString(op.ParentIssueID)
			} else {
				chat := dbfx.ChatSession(t, uuidToString(agent.ID))
				sourceCols["chat_session_id"] = chat
				dbfx.Exec(t, "UPDATE seeyon_workflow_document SET issue_id=NULL,chat_session_id=$2,project_locked=false WHERE id=$1", op.DocumentID, chat)
			}
			source := dbfx.Task(t, uuidToString(agent.ID), sourceCols)
			if _, err := testHandler.Queries.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{TaskID: parseUUID(source), WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, Revision: 1, Text: "Immutable legacy task context"}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM seeyon_workflow_task_snapshot WHERE task_id=$1", source) })
			token := fmt.Sprintf("mat_off_bind_%d", time.Now().UnixNano())
			if _, err := testHandler.Queries.CreateTaskToken(ctx, db.CreateTaskTokenParams{TokenHash: auth.HashToken(token), TaskID: parseUUID(source), AgentID: agent.ID, WorkspaceID: op.WorkspaceID, UserID: parseUUID(testUserID), ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM task_token WHERE task_id=$1", source) })
			oldEnabled, err := testHandler.Queries.SeeyonWorkflowEnabled(ctx, op.WorkspaceID)
			if err != nil {
				t.Fatal(err)
			}
			dbfx.Exec(t, "INSERT INTO seeyon_workflow_config(workspace_id,enabled) VALUES($1,false) ON CONFLICT(workspace_id) DO UPDATE SET enabled=false", testWorkspaceID)
			t.Cleanup(func() {
				dbfx.Exec(t, "UPDATE seeyon_workflow_config SET enabled=$2 WHERE workspace_id=$1", testWorkspaceID, oldEnabled)
			})
			// Native Issue allocation must remain ahead of fixture-inserted numbers.
			dbfx.Exec(t, "UPDATE workspace SET issue_counter=GREATEST(issue_counter,(SELECT COALESCE(max(number),0) FROM issue WHERE workspace_id=$1)) WHERE id=$1", testWorkspaceID)
			before, err := testHandler.Queries.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: op.WorkspaceID, ID: op.DocumentID})
			if err != nil {
				t.Fatal(err)
			}
			router := chi.NewRouter()
			router.Use(middleware.Auth(testHandler.Queries, nil, nil))
			router.Use(middleware.RequireWorkspaceMember(testHandler.Queries))
			router.Post("/api/issues", testHandler.CreateIssue)
			title := fmt.Sprintf("Forbidden automatic legacy binding %d", time.Now().UnixNano())
			body := map[string]any{"title": title, "status": "backlog", "project_id": uuidToString(op.ProjectID)}
			if childBinding {
				body["parent_issue_id"] = uuidToString(op.ParentIssueID)
				body["workflow_node_id"] = op.NodeID
				body["assignee_type"] = "member"
				body["assignee_id"] = testUserID
			}
			payload, _ := json.Marshal(body)
			request := httptest.NewRequest(http.MethodPost, "/api/issues", strings.NewReader(string(payload)))
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("X-Workspace-ID", testWorkspaceID)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != 403 || !strings.Contains(response.Body.String(), "workflow_disabled") {
				t.Fatalf("legacy binding bypassed read-only mode: %d/%s", response.Code, response.Body.String())
			}
			if count := dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id=$1 AND title=$2", testWorkspaceID, title); count != 0 {
				t.Fatal("refused automatic binding left an orphan Issue")
			}
			after, err := testHandler.Queries.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: op.WorkspaceID, ID: op.DocumentID})
			if err != nil {
				t.Fatal(err)
			}
			if after.Version != before.Version || after.IssueID != before.IssueID || after.ActiveRevision != before.ActiveRevision || string(after.Graph) != string(before.Graph) {
				t.Fatal("refused automatic binding changed reference")
			}
			snapshot, err := testHandler.Queries.SeeyonGetWorkflowTaskSnapshot(ctx, parseUUID(source))
			if err != nil || snapshot.Text != "Immutable legacy task context" {
				t.Fatalf("old fixed snapshot changed: %v", err)
			}
		})
	}
}
