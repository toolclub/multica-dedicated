package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestWorkflowAnyMemberCanRenewOwnCredentialAuthorization(t *testing.T) {
	for _, departed := range []bool{false, true} {
		name := "existing-originator"
		if departed {
			name = "departed-originator"
		}
		t.Run(name, func(t *testing.T) {
			if testHandler == nil {
				t.Skip("database not available")
			}
			wireVariables(t)
			ctx := context.Background()
			ws, agent := seedConfirmationAgent(t, "workflow-authorization-"+name, "Use $WORKFLOW_SHARED_TOKEN for the approved task")
			dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "workspace", "target_id": ws, "created_by": testUserID}, "agent_id=$1", agent)
			requireCredentialSharingConfirmation(t, ws)
			dbfx.Exec(t, "INSERT INTO seeyon_workflow_config(workspace_id,enabled) VALUES($1,true) ON CONFLICT(workspace_id) DO UPDATE SET enabled=true", ws)
			setConfirmationVariable(t, "WORKFLOW_SHARED_TOKEN", "current-member-secret")
			var oldUser string
			if err := testPool.QueryRow(ctx, "SELECT user_id::text FROM member WHERE workspace_id=$1 AND role='owner'", ws).Scan(&oldUser); err != nil {
				t.Fatal(err)
			}
			if _, err := testHandler.Variables.SetVariable(ctx, parseUUID(oldUser), "WORKFLOW_SHARED_TOKEN", "old-originator-secret", nil, parseUUID(oldUser)); err != nil {
				t.Fatal(err)
			}
			project := dbfx.Project(t, "Credential authorization project", testutil.Cols{"workspace_id": ws})
			parent := dbfx.Issue(t, "Credential authorization parent", testutil.Cols{"workspace_id": ws, "project_id": project, "assignee_type": "member", "assignee_id": testUserID})
			child := dbfx.Issue(t, "Newly added shared agent", testutil.Cols{"workspace_id": ws, "project_id": project, "parent_issue_id": parent, "assignee_type": "agent", "assignee_id": agent, "status": "backlog"})
			graph := workflows.Graph{Nodes: []workflows.Node{{ID: "shared", Title: "Shared delivery", Description: "Execute on the shared worker", Assignee: &workflows.Assignee{Type: "agent", ID: agent}, IssueID: child}}, Edges: []workflows.Edge{}}
			raw, _ := json.Marshal(graph)
			hash := workflows.SemanticPlanHash(parseUUID(project), graph)
			ref := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": ws, "kind": "reference", "owner_id": oldUser, "name": "Updated plan", "graph": raw, "active_revision": 1, "project_id": project, "issue_id": parent, "orchestration_required": true})
			dbfx.InsertNoID(t, "seeyon_workflow_revision", testutil.Cols{"document_id": ref, "revision": 1, "name": "Updated plan", "graph": raw, "text": "Plan", "created_by": oldUser}, "document_id=$1", ref)
			dbfx.InsertNoID(t, "seeyon_workflow_execution", testutil.Cols{"workspace_id": ws, "document_id": ref, "state": "active", "graph": raw, "plan_hash": hash, "confirmed_by": oldUser, "credential_sharing_confirmed": false}, "document_id=$1", ref)
			dbfx.InsertNoID(t, "seeyon_workflow_node", testutil.Cols{"workspace_id": ws, "document_id": ref, "node_id": "shared", "round": 1, "dispatch_epoch": 1, "state": "ready", "issue_id": child, "input_rounds": []byte("{}")}, "document_id=$1", ref)
			t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM seeyon_workflow_operation WHERE document_id=$1", ref) })
			if departed {
				dbfx.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", ws, oldUser)
			}
			router := chi.NewRouter()
			workflows.RegisterOrchestration(router, testHandler.Queries, testHandler.TxStarter, testHandler)
			path := "/api/seeyon/workflows/references/" + ref + "/execution"
			get := withWorkspaceMemberContext(t, newRequest(http.MethodGet, path, nil), ws)
			var status map[string]any
			testutil.Call(t, router.ServeHTTP, get).Want(200).JSON(&status)
			if status["authorization_required"] != true {
				t.Fatalf("missing authorization recovery: %v", status)
			}
			body := map[string]any{"plan_hash": hash, "authorize_execution": true}
			request := withWorkspaceMemberContext(t, newRequest(http.MethodPost, path+"/confirm", body), ws)
			var refused map[string]any
			testutil.Call(t, router.ServeHTTP, request).Want(409).JSON(&refused)
			if refused["code"] != credentialSharingConfirmationCode {
				t.Fatalf("native sharing contract changed: %v", refused)
			}
			before, err := testHandler.Queries.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: parseUUID(ws), DocumentID: parseUUID(ref)})
			if err != nil || uuidToString(before.ConfirmedBy) != oldUser || before.CredentialSharingConfirmed {
				t.Fatal("unconfirmed member borrowed the old principal")
			}
			request = withWorkspaceMemberContext(t, newRequest(http.MethodPost, path+"/confirm", body), ws)
			request.Header.Set(sharing.ConfirmationHeader, "1")
			testutil.Call(t, router.ServeHTTP, request).Want(200).JSON(&status)
			if status["confirmed_by"] != testUserID || status["credential_sharing_confirmed"] != true || status["authorization_required"] != false {
				t.Fatalf("own authorization not recovered: %v", status)
			}
			after, err := testHandler.Queries.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: parseUUID(ws), DocumentID: parseUUID(ref)})
			if err != nil || after.Generation != before.Generation || string(after.Graph) != string(before.Graph) {
				t.Fatal("authorization changed the plan or generation")
			}
		})
	}
}
