package handler

import (
	"context"
	"encoding/json"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestSeeyonDelegatedWorkflowAcceptanceKeepsAgentAttribution(t *testing.T) {
	ctx := context.Background()
	agent, chat, runtime, _ := setupDirectChatSession(t, ctx, "Delegated review")
	project := dbfx.Project(t, "Review project")
	parent := dbfx.Issue(t, "Review parent", testutil.Cols{"project_id": project})
	issue := dbfx.Issue(t, "Review node", testutil.Cols{"project_id": project, "parent_issue_id": parent, "status": "in_review", "assignee_type": "member", "assignee_id": testUserID})
	g := workflows.Graph{Nodes: []workflows.Node{{ID: "review", Title: "Review", Description: "Inspect delivery", RequiresConfirmation: true, IssueID: issue, Assignee: &workflows.Assignee{Type: "member", ID: testUserID}}}, Edges: []workflows.Edge{}}
	raw, _ := json.Marshal(g)
	ref := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": testWorkspaceID, "owner_id": testUserID, "kind": "reference", "name": "Review plan", "graph": raw, "issue_id": parent, "project_id": project, "active_revision": 1, "orchestration_required": true})
	dbfx.InsertNoID(t, "seeyon_workflow_revision", testutil.Cols{"document_id": ref, "revision": 1, "name": "Review plan", "graph": raw, "text": "Review plan", "created_by": testUserID}, "document_id=$1", ref)
	hash := workflows.SemanticPlanHash(parseUUID(project), g)
	dbfx.InsertNoID(t, "seeyon_workflow_execution", testutil.Cols{"workspace_id": testWorkspaceID, "document_id": ref, "state": "active", "graph": raw, "plan_hash": hash, "confirmed_by": testUserID, "generation": 1, "version": 1}, "document_id=$1", ref)
	dbfx.InsertNoID(t, "seeyon_workflow_node", testutil.Cols{"workspace_id": testWorkspaceID, "document_id": ref, "node_id": "review", "issue_id": issue, "round": 1, "dispatch_epoch": 1, "state": "review", "input_rounds": []byte(`{}`)}, "document_id=$1", ref)
	source := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "chat_session_id": chat, "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID, "initiator_user_id": testUserID})
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_operation", "seeyon_workflow_run", "seeyon_workflow_node", "seeyon_workflow_execution"} {
			dbfx.Exec(t, "DELETE FROM "+table+" WHERE document_id=$1", ref)
		}
	})
	h := *testHandler
	h.Bus = events.New()
	var acceptedBy events.Event
	h.Bus.Subscribe(protocol.EventIssueUpdated, func(event events.Event) {
		if payload, ok := event.Payload.(map[string]any); ok {
			if updated, ok := payload["issue"].(IssueResponse); ok && updated.ID == issue && updated.Status == "done" {
				acceptedBy = event
			}
		}
	})
	o := &workflows.Orchestrator{Q: h.Queries, TX: h.TxStarter, Executor: &h}
	observed, err := testHandler.Queries.GetIssue(ctx, parseUUID(issue))
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Accept(workflows.WithOperationActor(ctx, "agent", parseUUID(agent), parseUUID(source)), parseUUID(testWorkspaceID), parseUUID(ref), parseUUID(testUserID), 1, "review", 1, observed.Revision)
	if err != nil {
		t.Fatal(err)
	}
	// The source run may finish before the durable operation is executed.
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", source)
	status, err := o.Reconcile(ctx, parseUUID(testWorkspaceID), parseUUID(ref))
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Nodes) != 1 || status.Nodes[0].State != "accepted" {
		t.Fatalf("review not accepted: %+v", status)
	}
	if acceptedBy.ActorType != "agent" || acceptedBy.ActorID != agent {
		t.Fatal("delegated acceptance was not attributed to the Agent")
	}
	if dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='accept' AND payload->>'actor_type'='agent' AND payload->>'source_task_id'=$2", ref, source) != 1 {
		t.Fatal("durable acceptance lost its source task")
	}
}

func TestSeeyonWorkflowCancelRejectsOtherNode(t *testing.T) {
	ctx := context.Background()
	agent, _, runtime, _ := setupDirectChatSession(t, ctx, "Cancellation scope")
	project := dbfx.Project(t, "Cancellation project")
	parent := dbfx.Issue(t, "Cancellation parent", testutil.Cols{"project_id": project})
	issue := dbfx.Issue(t, "Other node", testutil.Cols{"project_id": project, "parent_issue_id": parent})
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue, "status": "running"})
	ref := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": testWorkspaceID, "owner_id": testUserID, "kind": "reference", "name": "Cancel plan", "graph": []byte(`{"nodes":[],"edges":[]}`), "issue_id": parent, "project_id": project})
	dbfx.InsertNoID(t, "seeyon_workflow_execution", testutil.Cols{"workspace_id": testWorkspaceID, "document_id": ref, "state": "active", "graph": []byte(`{"nodes":[],"edges":[]}`), "plan_hash": "test", "confirmed_by": testUserID}, "document_id=$1", ref)
	dbfx.InsertNoID(t, "seeyon_workflow_node", testutil.Cols{"workspace_id": testWorkspaceID, "document_id": ref, "node_id": "other", "issue_id": issue, "round": 1, "dispatch_epoch": 1, "state": "running", "input_rounds": []byte(`{}`)}, "document_id=$1", ref)
	op := workflows.WorkflowOperation{WorkspaceID: parseUUID(testWorkspaceID), DocumentID: parseUUID(ref), NodeID: "target", Round: 1, DispatchEpoch: 1, OriginatorID: parseUUID(testUserID)}
	if err := testHandler.CancelWorkflowRun(ctx, op, parseUUID(task)); err == nil {
		t.Fatal("cancelled another node's run")
	}
	current, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(task))
	if err != nil || current.Status != "running" {
		t.Fatalf("unrelated run changed: %s %v", current.Status, err)
	}
	op.NodeID = "other"
	if err := testHandler.CancelWorkflowRun(ctx, op, parseUUID(task)); err != nil {
		t.Fatal(err)
	}
	current, err = testHandler.Queries.GetAgentTask(ctx, parseUUID(task))
	if err != nil || current.Status != "cancelled" {
		t.Fatalf("target run not cancelled: %s %v", current.Status, err)
	}
	// Ensure the fixture remains workspace scoped even when the node ID matches.
	op.WorkspaceID = parseUUID("00000000-0000-0000-0000-000000000001")
	if err := testHandler.CancelWorkflowRun(ctx, op, parseUUID(task)); err == nil {
		t.Fatal("cross-workspace cancellation accepted")
	}
}
