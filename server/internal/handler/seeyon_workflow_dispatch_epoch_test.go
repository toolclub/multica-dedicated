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

func TestSeeyonManagedIssueRejectsStillValidOldMATWithinSameRound(t *testing.T) {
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
	op.Node.Assignee = &workflows.Assignee{Type: "agent", ID: uuidToString(agent.ID)}
	graph := workflows.Graph{Nodes: []workflows.Node{op.Node}, Edges: []workflows.Edge{}}
	raw, _ := json.Marshal(graph)
	dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", uuidToString(op.DocumentID), raw, workflows.SemanticPlanHash(parent.ProjectID, graph))
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", uuidToString(op.DocumentID), raw)
	dbfx.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1 AND revision=1", uuidToString(op.DocumentID), raw)
	dbfx.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", uuidToString(op.IssueID), uuidToString(agent.ID))
	tokens := make([]string, 2)
	tasks := make([]string, 2)
	for i := range tokens {
		status := "dispatched"
		if i == 1 {
			status = "running"
		}
		tasks[i] = dbfx.Task(t, uuidToString(agent.ID), testutil.Cols{"issue_id": uuidToString(op.IssueID), "runtime_id": uuidToString(agent.RuntimeID), "status": status, "originator_user_id": testUserID, "accountable_user_id": testUserID})
		if err := testHandler.Queries.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: parseUUID(tasks[i]), WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID, Round: op.Round, DispatchEpoch: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
		tokens[i] = fmt.Sprintf("mat_epoch_%d_%d", time.Now().UnixNano(), i)
		if _, err := testHandler.Queries.CreateTaskToken(ctx, db.CreateTaskTokenParams{TokenHash: auth.HashToken(tokens[i]), TaskID: parseUUID(tasks[i]), AgentID: agent.ID, WorkspaceID: op.WorkspaceID, UserID: parseUUID(testUserID), ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}}); err != nil {
			t.Fatal(err)
		}
		taskID := tasks[i]
		t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM task_token WHERE task_id=$1", taskID) })
	}
	dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='running',run_id=$2,dispatch_epoch=2 WHERE document_id=$1 AND node_id=$3", uuidToString(op.DocumentID), tasks[1], op.NodeID)
	router := chi.NewRouter()
	router.Use(middleware.Auth(testHandler.Queries, nil, nil))
	router.Use(middleware.RequireWorkspaceMember(testHandler.Queries))
	router.Put("/api/issues/{id}", testHandler.UpdateIssue)
	for i, token := range tokens {
		body := fmt.Sprintf(`{"description":"epoch %d update"}`, i+1)
		req := httptest.NewRequest(http.MethodPut, "/api/issues/"+uuidToString(op.IssueID), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		// Auth must derive the task from a real valid mat token, overriding forgery.
		req.Header.Set("X-Task-ID", tasks[1])
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		want := http.StatusConflict
		if i == 1 {
			want = http.StatusOK
		}
		if out.Code != want {
			t.Fatalf("epoch %d: status=%d want=%d body=%s", i+1, out.Code, want, out.Body.String())
		}
		if i == 0 && !strings.Contains(out.Body.String(), "workflow_stale_dispatch") {
			t.Fatalf("old token rejection=%s", out.Body.String())
		}
	}
	if _, err := testHandler.Queries.GetTaskTokenByHash(ctx, auth.HashToken(tokens[0])); err != nil {
		t.Fatalf("test must retain old token validity: %v", err)
	}
}
