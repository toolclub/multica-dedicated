package workflows

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestWorkflowMemberCanSupplyOwnAuthorization(t *testing.T) {
	f := setupNodeAcceptance(t)
	ctx := context.Background()
	path := "/references/" + f.document + "/execution"
	before := f.request(t, "GET", path, nil, 200, "X-User-ID", f.colleague)
	f.request(t, "POST", path+"/confirm", map[string]any{"plan_hash": before["plan_hash"], "authorize_execution": true}, 200, "X-User-ID", f.colleague, sharing.ConfirmationHeader, "1")
	current, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: uid(f.document)})
	if err != nil || current.ConfirmedBy != uid(f.colleague) || !current.CredentialSharingConfirmed {
		t.Fatalf("member's own authorization not adopted: %+v %v", current, err)
	}
	after := f.request(t, "GET", path, nil, 200, "X-User-ID", f.colleague)
	if after["credential_sharing_confirmed"] != true || after["authorization_required"] == true {
		t.Fatalf("authorization state not visible: %v", after)
	}
	for _, raw := range after["nodes"].([]any) {
		n := raw.(map[string]any)
		if n["round"] != float64(1) {
			t.Fatalf("authorization reset node: %v", n)
		}
	}
}

func TestWorkflowMemberCanRecoverDepartedOriginator(t *testing.T) {
	f := setupNodeAcceptance(t)
	ctx := context.Background()
	ws, id := uid(f.ws), uid(f.document)
	ex, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
	if err != nil {
		t.Fatal(err)
	}
	// The departing originator is not a planned worker in this scenario.
	graph := f.graph
	for i := range graph.Nodes {
		graph.Nodes[i].Assignee = &Assignee{Type: "member", ID: f.nodeOwner}
		f.Exec(t, "UPDATE issue SET assignee_id=$2 WHERE id=$1", graph.Nodes[i].IssueID, f.nodeOwner)
	}
	raw, _ := json.Marshal(graph)
	hash := SemanticPlanHash(uid(f.project), graph)
	f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", id, raw)
	f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1", id, raw)
	f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", id, raw, hash)
	op := WorkflowOperation{Kind: OperationStart, Key: "originator-recovery", WorkspaceID: ws, DocumentID: id, NodeID: "b", Round: 1, DispatchEpoch: 1, Generation: ex.Generation, OriginatorID: uid(f.user), PlanHash: hash, IssueID: uid(graph.Nodes[1].IssueID), Node: graph.Nodes[1]}
	payload, _ := json.Marshal(op)
	if _, err := f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: op.Key, NodeID: op.NodeID, Round: 1, Kind: op.Kind, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", ws, uid(f.user))
	path := "/references/" + f.document + "/execution"
	before := f.request(t, "GET", path, nil, 200, "X-User-ID", f.colleague)
	if before["authorization_required"] != true || !containsExecutionAction(before["allowed_actions"].([]any), "authorize") {
		t.Fatalf("departed originator has no recovery action: %v", before)
	}
	f.request(t, "POST", path+"/confirm", map[string]any{"plan_hash": hash, "authorize_execution": true}, 200, "X-User-ID", f.colleague)
	current, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
	if err != nil || current.ConfirmedBy != uid(f.colleague) || current.CredentialSharingConfirmed {
		t.Fatalf("recovery lost new identity or borrowed consent: %+v %v", current, err)
	}
	queued, err := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: op.Key})
	if err != nil {
		t.Fatal(err)
	}
	var rebound WorkflowOperation
	if err = json.Unmarshal(queued.Payload, &rebound); err != nil {
		t.Fatal(err)
	}
	if rebound.OriginatorID != uid(f.colleague) || rebound.CredentialSharingConfirmed {
		t.Fatalf("future dispatch kept departed credentials: %+v", rebound)
	}
}

func TestWorkflowPendingPlanKeepsMatchingAuthorizationAcrossRevisionRepair(t *testing.T) {
	for _, explicit := range []bool{true, false} {
		name := "legacy-confirmation-header"
		if explicit {
			name = "explicit-authorization-action"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("AUTH_PROVIDER", "ldap")
			f, o, g, x, _ := setupPlanUpdate(t)
			ctx := context.Background()
			ws := uid(f.ws)
			x.acknowledge = true
			f.Exec(t, "UPDATE seeyon_workflow_execution SET credential_sharing_confirmed=true WHERE document_id=$1", f.document)
			added := f.Agent(t, "New plan participant", str(f.runtime))
			g.Nodes[0].Description = "Changed implementation requiring a new handoff"
			g.Nodes[1].Assignee = &Assignee{Type: "agent", ID: added}
			applyPlanUpdate(t, f, g)
			hash := SemanticPlanHash(uid(f.project), g)
			var authorizationErr error
			if explicit {
				_, authorizationErr = o.AuthorizeExecution(ctx, ws, f.document, uid(f.user), hash, true)
			} else {
				_, authorizationErr = o.Confirm(ctx, ws, f.document, uid(f.user), hash, true)
			}
			if authorizationErr != nil {
				t.Fatal(authorizationErr)
			}
			// A later layout save repairs the revision, not the approved participants.
			g.Nodes[0].Position = Position{X: 100, Y: 200}
			applyPlanUpdate(t, f, g)
			_, pending, ok, err := pendingPlanUpdate(ctx, f.q, ws, f.document)
			if err != nil || !ok || pending.AuthorizationUser != uid(f.user) || pending.AuthorizationPlanHash != hash || !pending.CredentialSharingConfirmed {
				t.Fatalf("equivalent revision lost authorization: %+v %v", pending, err)
			}
			for i := 0; i < 2; i++ {
				if err := o.advancePlanUpdate(ctx, ws, f.document); err != nil {
					t.Fatal(err)
				}
			}
			ex, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: f.document})
			if err != nil || ex.PlanHash != hash || !ex.CredentialSharingConfirmed {
				t.Fatalf("new participant cleared freshly checked authorization: %+v %v", ex, err)
			}

		})
	}
}

func TestExistingAuthorizationDoesNotRequireRepairingEveryDepartedAssignee(t *testing.T) {
	f := setupNodeAcceptance(t)
	ctx := context.Background()
	ws, id := uid(f.ws), uid(f.document)
	before, err := f.orchestrator.Status(ctx, ws, id)
	if err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", ws, uid(f.user))
	path := "/references/" + f.document + "/execution"
	f.request(t, "POST", path+"/confirm", map[string]any{"plan_hash": before.PlanHash, "authorize_execution": true}, 200, "X-User-ID", f.colleague)
	after, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
	if err != nil || after.ConfirmedBy != uid(f.colleague) {
		t.Fatalf("departed unrelated assignee blocked taking over dispatch: %+v %v", after, err)
	}
	// The unavailable assignee is not silently reassigned or reactivated.
	issue, err := f.q.GetIssue(ctx, uid(f.graph.Nodes[1].IssueID))
	if err != nil || issue.AssigneeID != uid(f.user) || issue.Status != "backlog" {
		t.Fatalf("authorization rewrote unavailable planned work: %+v %v", issue, err)
	}
	current, err := f.q.GetIssue(ctx, uid(f.graph.Nodes[0].IssueID))
	if err != nil {
		t.Fatal(err)
	}
	status, err := f.orchestrator.Status(ctx, ws, id)
	if err != nil {
		t.Fatal(err)
	}
	f.request(t, "POST", path+"/accept", map[string]any{"version": status.Version, "node_id": "a", "round": 1, "issue_revision": current.Revision}, 200, "X-User-ID", f.colleague)
}

func TestAuthorizationRecoversPendingAcceptanceWithoutChangingApprover(t *testing.T) {
	for _, working := range []bool{false, true} {
		name := "pending"
		if working {
			name = "in-flight-old-authorization-fails-at-retry-limit"
		}
		t.Run(name, func(t *testing.T) {
			f := setupNodeAcceptance(t)
			ctx := context.Background()
			ws, id := uid(f.ws), uid(f.document)
			status, err := f.orchestrator.Status(ctx, ws, id)
			if err != nil {
				t.Fatal(err)
			}
			issue, err := f.q.GetIssue(ctx, uid(f.graph.Nodes[0].IssueID))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.orchestrator.Accept(ctx, ws, id, uid(f.user), status.Version, "a", 1, issue.Revision); err != nil {
				t.Fatal(err)
			}
			var key string
			if err = f.Pool.QueryRow(ctx, "SELECT operation_key FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='accept'", id).Scan(&key); err != nil {
				t.Fatal(err)
			}
			var claimed db.SeeyonWorkflowOperation
			var oldIntent WorkflowOperation
			if working {
				claimed, err = f.q.SeeyonClaimWorkflowOperation(ctx, db.SeeyonClaimWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: key})
				if err != nil {
					t.Fatal(err)
				}
				claimed.Attempts = 10
				f.Exec(t, "UPDATE seeyon_workflow_operation SET attempts=10 WHERE document_id=$1 AND operation_key=$2", id, key)
				if err = json.Unmarshal(claimed.Payload, &oldIntent); err != nil {
					t.Fatal(err)
				}
			}
			f.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", ws, uid(f.user))
			if _, err = f.orchestrator.AuthorizeExecution(ctx, ws, id, uid(f.colleague), status.PlanHash, false); err != nil {
				t.Fatal(err)
			}
			row, err := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: key})
			if err != nil {
				t.Fatal(err)
			}
			var intent WorkflowOperation
			if err = json.Unmarshal(row.Payload, &intent); err != nil {
				t.Fatal(err)
			}
			if intent.OriginatorID != uid(f.colleague) || intent.ActorType != "member" || intent.ActorID != uid(f.user) || intent.Round != 1 || intent.IssueRevision != issue.Revision {
				t.Fatalf("approval intent lost recovery or provenance: %+v", intent)
			}
			if working {
				if row.State != OperationWorking || row.Attempts != claimed.Attempts || row.LeaseUntil != claimed.LeaseUntil {
					t.Fatal("authorization interfered with the existing claim")
				}
				if err = f.orchestrator.finish(ctx, claimed, oldIntent, WorkflowOperationResult{}, Fail(403, "workflow_originator_unavailable")); err != nil {
					t.Fatal(err)
				}
				row, err = f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: key})
				if err != nil || row.State != OperationPending || row.LeaseUntil.Valid {
					t.Fatalf("in-flight old authorization stranded the new permission: %+v %v", row, err)
				}
			}
			executor := f.orchestrator.Executor
			f.orchestrator.Executor = workflowExecutorFunc(func(ctx context.Context, op WorkflowOperation) (WorkflowOperationResult, error) {
				if _, err := f.q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: ws, UserID: op.OriginatorID}); err != nil {
					return WorkflowOperationResult{}, Fail(403, "workflow_originator_unavailable")
				}
				return executor.ExecuteWorkflowOperation(ctx, op)
			})
			after, err := f.orchestrator.Reconcile(ctx, ws, id)
			if err != nil {
				t.Fatal(err)
			}
			if nodeState(t, after, "a").State != NodeAccepted {
				t.Fatalf("pending approval did not recover: %+v", after)
			}
		})
	}
}
