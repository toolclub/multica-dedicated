package workflows

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type nodeAcceptanceFixture struct {
	*apiFixture
	orchestrator         *Orchestrator
	document             string
	graph                Graph
	nodeOwner, colleague string
}

type workflowConfirmationOriginatorProbe struct {
	*workflowTestExecutor
	t         *testing.T
	user      string
	isMachine bool
	checked   bool
}

func (p *workflowConfirmationOriginatorProbe) CheckWorkflowConfirmation(_ http.ResponseWriter, r *http.Request, _ db.SeeyonWorkflowDocument) bool {
	p.t.Helper()
	p.checked = true
	member, ok := middleware.MemberFromContext(r.Context())
	if !ok || str(member.UserID) != p.user || r.Header.Get("X-User-ID") != p.user || machine(r) != p.isMachine {
		p.t.Errorf("native confirmation received the wrong caller context: member=%s header=%s machine=%t", str(member.UserID), r.Header.Get("X-User-ID"), machine(r))
		return false
	}
	return true
}

func setupNodeAcceptance(t *testing.T) nodeAcceptanceFixture {
	t.Helper()
	f, o, id, graph, executor := setupOrchestration(t)
	ctx := context.Background()
	owner := f.User(t, "Node owner", "node-owner-"+f.ws+"@test.invalid")
	colleague := f.User(t, "Colleague", "node-colleague-"+f.ws+"@test.invalid")
	f.Member(t, f.ws, owner, "member")
	f.Member(t, f.ws, colleague, "member")
	graph.Nodes[0].Assignee = &Assignee{Type: "member", ID: owner}
	graph.Nodes[0].RequiresConfirmation = true
	f.Exec(t, "UPDATE issue SET assignee_id=$2 WHERE id=$1", graph.Nodes[0].IssueID, owner)
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(id)})
	if err != nil {
		t.Fatal(err)
	}
	path := "/references/" + id
	updated := f.request(t, "PATCH", path, map[string]any{"version": d.Version, "graph": graph}, 200)
	f.request(t, "POST", path+"/apply", map[string]any{"version": version(updated)}, 200)
	status, err := o.Status(ctx, uid(f.ws), uid(id))
	status = mustStatus(t, status, err)
	_, err = o.Confirm(ctx, uid(f.ws), uid(id), uid(f.user), status.PlanHash, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Reconcile(ctx, uid(f.ws), uid(id))
	if err != nil {
		t.Fatal(err)
	}
	setWorkflowIssueState(t, f, graph, "a", "in_review")
	status, err = o.Reconcile(ctx, uid(f.ws), uid(id))
	status = mustStatus(t, status, err)
	if nodeState(t, status, "a").State != NodeReview {
		t.Fatal("fixture is not awaiting human acceptance")
	}
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, executor)
	return nodeAcceptanceFixture{f, o, id, graph, owner, colleague}
}

func TestWorkspaceMembersCanAdvanceAccessibleWorkflow(t *testing.T) {
	for _, actor := range []string{"node-owner", "other-member"} {
		for _, featureEnabled := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/enabled=%t", actor, featureEnabled), func(t *testing.T) {
				f := setupNodeAcceptance(t)
				ctx := context.Background()
				user := f.nodeOwner
				if actor == "other-member" {
					user = f.colleague
				}
				if !featureEnabled {
					f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
				}
				path := "/references/" + f.document + "/execution"
				observed := f.request(t, "GET", path, nil, 200, "X-User-ID", user)
				if !containsExecutionAction(observed["allowed_actions"].([]any), "pause") {
					t.Fatalf("workspace member cannot advance the workflow: %v", observed)
				}
				for _, raw := range observed["nodes"].([]any) {
					node := raw.(map[string]any)
					actions := node["allowed_actions"].([]any)
					if node["node_id"] == "a" {
						if !containsExecutionAction(actions, "accept") || !containsExecutionAction(actions, "rework") {
							t.Fatalf("member cannot see the available acceptance: %v", node)
						}
					} else if containsExecutionAction(actions, "accept") {
						t.Fatalf("waiting node gained acceptance: %v", node)
					}
				}
				paused := f.request(t, "POST", path+"/pause", map[string]any{"version": observed["version"]}, 200, "X-User-ID", user)
				f.request(t, "POST", path+"/resume", map[string]any{"version": paused["version"]}, 200, "X-User-ID", user)
				observed = f.request(t, "GET", path, nil, 200, "X-User-ID", user)
				doc, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(f.document)})
				if err != nil {
					t.Fatal(err)
				}
				issue, err := f.q.GetIssue(ctx, uid(f.graph.Nodes[0].IssueID))
				if err != nil {
					t.Fatal(err)
				}
				body := map[string]any{"version": observed["version"], "node_id": "a", "round": 1, "issue_revision": issue.Revision}
				if actor == "other-member" {
					body["acceptance_evidence"] = &AcceptanceEvidence{Note: "Checked address book scope"}
				}
				f.request(t, "POST", path+"/accept", body, 200, "X-User-ID", user)
				status, err := f.orchestrator.Reconcile(ctx, uid(f.ws), uid(f.document))
				status = mustStatus(t, status, err)
				if nodeState(t, status, "a").State != NodeAccepted || status.ConfirmedBy != f.user {
					t.Fatalf("acceptance did not preserve the execution owner: %+v", status)
				}
				if len(status.Participation) != 1 || status.Participation[0].NodeID != "a" || status.Participation[0].MemberAccepts != 1 || status.Participation[0].AgentAccepts != 0 {
					t.Fatalf("member decision counts: %+v", status.Participation)
				}
				if actor == "other-member" {
					e := nodeState(t, status, "a").AcceptanceEvidence
					if e == nil || e.Note != "Checked address book scope" {
						t.Fatalf("missing optional review receipt: %#v", e)
					}
				}
				after, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(f.document)})
				if err != nil || after.Version != doc.Version || string(after.Graph) != string(doc.Graph) || after.ActiveRevision != doc.ActiveRevision {
					t.Fatalf("acceptance edited the plan: %+v %v", after, err)
				}
				var who string
				if err := f.Pool.QueryRow(ctx, "SELECT payload->>'originator_id' FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id='a' AND kind='accept'", uid(f.document)).Scan(&who); err != nil || who != user {
					t.Fatalf("acceptance lost the actual human actor: %q %v", who, err)
				}
			})
		}
	}
}

func TestReadableMemberAcceptancePreservesStateGates(t *testing.T) {
	f := setupNodeAcceptance(t)
	ctx := context.Background()
	path := "/references/" + f.document + "/execution"
	status, err := f.orchestrator.Status(ctx, uid(f.ws), uid(f.document))
	status = mustStatus(t, status, err)
	issue, err := f.q.GetIssue(ctx, uid(f.graph.Nodes[0].IssueID))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, code string
		version    int64
		round      int32
		revision   int64
		node       string
	}{
		{"round", "workflow_acceptance_stale", status.Version, 2, issue.Revision, "a"},
		{"revision", "workflow_acceptance_stale", status.Version, 1, issue.Revision - 1, "a"},
		{"waiting-node", "workflow_acceptance_stale", status.Version, 1, 1, "b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := f.request(t, "POST", path+"/accept", map[string]any{"version": tc.version, "node_id": tc.node, "round": tc.round, "issue_revision": tc.revision}, 409, "X-User-ID", f.colleague)
			if response["code"] != tc.code {
				t.Fatalf("state refusal=%v want %s", response, tc.code)
			}
		})
	}
	if got := f.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND kind='accept'", f.document); got != 0 {
		t.Fatalf("refused acceptance left %d operations", got)
	}
}

func TestNodeAcceptanceRequiresWorkspaceAndReferenceVisibility(t *testing.T) {
	f := setupNodeAcceptance(t)
	path := "/references/" + f.document + "/execution"
	outsider := f.User(t, "Outsider", "node-outsider-"+f.ws+"@test.invalid")
	for _, method := range []string{"GET", "POST"} {
		requestPath := path
		if method == "POST" {
			requestPath += "/accept"
		}
		f.request(t, method, requestPath, nil, 404, "X-User-ID", outsider)
	}
	foreign := f.Workspace(t, "Other workspace", "foreign-node-"+f.ws)
	f.Member(t, foreign, f.colleague, "member")
	f.request(t, "POST", path+"/accept", map[string]any{}, 404, "X-User-ID", f.colleague, "X-Test-Workspace", foreign)
	// A private unbound reference is not shared merely by membership.
	f.Exec(t, "UPDATE seeyon_workflow_document SET issue_id=NULL WHERE id=$1", f.document)
	f.request(t, "GET", path, nil, 404, "X-User-ID", f.colleague)
	f.request(t, "POST", path+"/accept", map[string]any{}, 404, "X-User-ID", f.colleague)
}

func containsExecutionAction(actions []any, wanted string) bool {
	for _, action := range actions {
		if action == wanted {
			return true
		}
	}
	return false
}

func TestLiveWorkflowTasksCanAcceptFlaggedNodesAndEditReferences(t *testing.T) {
	for _, source := range []string{"parent", "child"} {
		t.Run(source, func(t *testing.T) {
			f := setupNodeAcceptance(t)
			ctx := context.Background()
			doc, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(f.document)})
			if err != nil {
				t.Fatal(err)
			}
			runtime := f.Runtime(t, "Collaborating runtime")
			agent := f.Agent(t, "Collaborating Mika", runtime)
			sourceIssue := str(doc.IssueID)
			if source == "child" {
				sourceIssue = f.graph.Nodes[0].IssueID
			}
			task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": sourceIssue, "originator_user_id": f.colleague, "accountable_user_id": f.colleague, "status": "running"})
			if source == "child" {
				if err := f.q.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: uid(task), WorkspaceID: uid(f.ws), DocumentID: uid(f.document), NodeID: "a", Round: 1, DispatchEpoch: 1}); err != nil {
					t.Fatal(err)
				}
			}
			f.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{"task_id": task, "workspace_id": f.ws, "document_id": f.document, "revision": 1, "text": "Workflow collaboration context"}, "task_id=$1", task)
			headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent, "X-User-ID", f.user}
			path := "/references/" + f.document + "/execution"
			observed := f.request(t, "GET", path, nil, 200, headers...)
			if !containsExecutionAction(observed["allowed_actions"].([]any), "pause") {
				t.Fatalf("live Agent lost workflow controls: %v", observed)
			}
			for _, raw := range observed["nodes"].([]any) {
				node := raw.(map[string]any)
				if node["node_id"] == "a" && !containsExecutionAction(node["allowed_actions"].([]any), "accept") {
					t.Fatalf("requires_confirmation incorrectly excludes the delegated Agent: %v", node)
				}
			}
			renamed := f.request(t, "PATCH", "/references/"+f.document, map[string]any{"version": doc.Version, "name": "Plan updated by a delegated Agent"}, 200, headers...)
			if renamed["name"] != "Plan updated by a delegated Agent" {
				t.Fatal("delegated Agent could not update the visible reference")
			}
			observed = f.request(t, "GET", path, nil, 200, headers...)
			issue, err := f.q.GetIssue(ctx, uid(f.graph.Nodes[0].IssueID))
			if err != nil {
				t.Fatal(err)
			}
			body := map[string]any{"version": observed["version"], "node_id": "a", "round": 1, "issue_revision": issue.Revision, "actor_type": "member", "user_id": f.user}
			f.request(t, "POST", path+"/accept", body, 200, headers...)
			status, err := f.orchestrator.Reconcile(ctx, uid(f.ws), uid(f.document))
			status = mustStatus(t, status, err)
			if nodeState(t, status, "a").State != NodeAccepted {
				t.Fatal("delegated Agent acceptance did not commit")
			}
			var originator string
			if err := f.Pool.QueryRow(ctx, "SELECT payload->>'originator_id' FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id='a' AND kind='accept'", uid(f.document)).Scan(&originator); err != nil || originator != f.colleague {
				t.Fatalf("request fields replaced the native originator: %q %v", originator, err)
			}
			var actorType, actorID, sourceTask string
			if err := f.Pool.QueryRow(ctx, "SELECT payload->>'actor_type',payload->>'actor_id',payload->>'source_task_id' FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id='a' AND kind='accept'", uid(f.document)).Scan(&actorType, &actorID, &sourceTask); err != nil || actorType != "agent" || actorID != agent || sourceTask != task {
				t.Fatalf("delegated approval lost Agent identity: %s/%s/%s %v", actorType, actorID, sourceTask, err)
			}
		})
	}
}

func TestWorkspaceMembersAndWorkflowAgentsCanReworkWithoutCoordinatorRole(t *testing.T) {
	for _, caller := range []string{"member", "agent-third-round"} {
		t.Run(caller, func(t *testing.T) {
			f := setupNodeAcceptance(t)
			ctx := context.Background()
			headers := []string{"X-User-ID", f.colleague}
			round := int32(1)
			if caller == "agent-third-round" {
				round = 3
				f.Exec(t, "UPDATE seeyon_workflow_node SET round=3 WHERE document_id=$1", f.document)
				doc, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(f.document)})
				if err != nil {
					t.Fatal(err)
				}
				runtime := f.Runtime(t, "Rework collaboration")
				agent := f.Agent(t, "Rework helper", runtime)
				task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": str(doc.IssueID), "originator_user_id": f.colleague, "accountable_user_id": f.colleague, "status": "running"})
				headers = []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent}
			}
			path := "/references/" + f.document + "/execution"
			observed := f.request(t, "GET", path, nil, 200, headers...)
			f.request(t, "POST", path+"/rework", map[string]any{"version": observed["version"], "node_id": "a", "reason": "An accessible participant requested a revised delivery"}, 200, headers...)
			status, err := f.orchestrator.Status(ctx, uid(f.ws), uid(f.document))
			status = mustStatus(t, status, err)
			if len(status.Participation) != 1 {
				t.Fatalf("expected one acted-on node: %+v", status.Participation)
			}
			stats := status.Participation[0]
			if stats.NodeID != "a" || stats.MemberReworks+stats.AgentReworks != 1 || (stats.AgentReworks == 1) != (caller == "agent-third-round") {
				t.Fatalf("wrong rework attribution for %s: %+v", caller, stats)
			}
			if nodeState(t, status, "a").Round != round+1 || nodeState(t, status, "a").State != NodeWaiting {
				t.Fatalf("authorized rework did not start a new round: %+v", status)
			}
			for _, original := range f.graph.Nodes {
				if nodeState(t, status, original.ID).IssueID != original.IssueID {
					t.Fatalf("rework replaced the original Issue: %+v", status)
				}
			}
		})
	}
}

func TestWorkspaceMembersAndWorkflowAgentsCanConfirmAppliedPlan(t *testing.T) {
	for _, caller := range []string{"member", "agent"} {
		for _, existing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/existing=%t", caller, existing), func(t *testing.T) {
				f, o, id, _, executor := setupOrchestration(t)
				ctx := context.Background()
				colleague := f.User(t, "Confirming colleague", "confirm-colleague-"+f.ws+"@test.invalid")
				f.Member(t, f.ws, colleague, "member")
				status, err := o.Status(ctx, uid(f.ws), uid(id))
				status = mustStatus(t, status, err)
				if existing {
					_, err = o.Confirm(ctx, uid(f.ws), uid(id), uid(f.user), status.PlanHash, false)
					if err != nil {
						t.Fatal(err)
					}
				}
				probe := &workflowConfirmationOriginatorProbe{workflowTestExecutor: executor, t: t, user: colleague, isMachine: caller == "agent"}
				RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, probe)
				headers := []string{"X-User-ID", colleague}
				if caller == "agent" {
					doc, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(id)})
					if err != nil {
						t.Fatal(err)
					}
					runtime := f.Runtime(t, "Confirming runtime")
					agent := f.Agent(t, "Confirming helper", runtime)
					task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": str(doc.IssueID), "originator_user_id": colleague, "accountable_user_id": colleague, "status": "running"})
					headers = []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent}
				}
				f.request(t, "POST", "/references/"+id+"/execution/confirm", map[string]any{"plan_hash": status.PlanHash}, 200, headers...)
				if !probe.checked {
					t.Fatal("workflow confirmation skipped native invocation/credential admission")
				}
			})
		}
	}
}

func TestWorkflowAgentCanQueueReworkFromItsOwnActiveNode(t *testing.T) {
	f := setupNodeAcceptance(t)
	ctx := context.Background()
	runtime := f.Runtime(t, "Node discussion runtime")
	agent := f.Agent(t, "Node discussion Mika", runtime)
	task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": f.graph.Nodes[0].IssueID, "status": "running", "originator_user_id": f.colleague, "accountable_user_id": f.colleague})
	f.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{"task_id": task, "workspace_id": f.ws, "document_id": f.document, "revision": 1, "text": "Node discussion context"}, "task_id=$1", task)
	if err := f.q.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: uid(task), WorkspaceID: uid(f.ws), DocumentID: uid(f.document), NodeID: "a", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent}
	path := "/references/" + f.document + "/execution"
	before := f.request(t, "GET", path, nil, 200, headers...)
	f.request(t, "POST", path+"/rework", map[string]any{"version": before["version"], "node_id": "a", "reason": "Replace the reviewed delivery after this discussion finishes"}, 200, headers...)
	row, update, pending, err := pendingPlanUpdate(ctx, f.q, uid(f.ws), uid(f.document))
	if err != nil || !pending || row.State != OperationPending {
		t.Fatalf("own-node rework was not durably queued: %+v %t %v", row, pending, err)
	}
	if update.ActorType != "agent" || update.ActorID != uid(agent) || update.RequestedBy != uid(f.colleague) || !stringIn(update.Sources, task) {
		t.Fatalf("queued rework lost its caller: %+v", update)
	}
	status, err := f.orchestrator.Status(ctx, uid(f.ws), uid(f.document))
	status = mustStatus(t, status, err)
	if nodeState(t, status, "a").Round != 1 || nodeState(t, status, "a").DispatchEpoch != 1 {
		t.Fatal("queued request revoked its still-active caller before settlement")
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", task)
	if err := f.orchestrator.advancePlanUpdate(ctx, uid(f.ws), uid(f.document)); err != nil {
		t.Fatal(err)
	}
	status, err = f.orchestrator.Status(ctx, uid(f.ws), uid(f.document))
	status = mustStatus(t, status, err)
	if nodeState(t, status, "a").Round != 2 || nodeState(t, status, "a").IssueID != f.graph.Nodes[0].IssueID {
		t.Fatalf("settled queue did not preserve and advance the node: %+v", status)
	}
}

func TestWorkflowTaskCollaborationRejectsInactiveAndUnrelatedContexts(t *testing.T) {
	f := setupNodeAcceptance(t)
	ctx := context.Background()
	runtime := f.Runtime(t, "Bound runtime")
	agent := f.Agent(t, "Bound Agent", runtime)
	task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": f.graph.Nodes[0].IssueID, "originator_user_id": f.colleague, "accountable_user_id": f.colleague, "status": "running"})
	f.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{"task_id": task, "workspace_id": f.ws, "document_id": f.document, "revision": 1, "text": "Valid source before retirement"}, "task_id=$1", task)
	path := "/references/" + f.document + "/execution"
	headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", agent}
	for _, state := range []string{"queued", "completed", "failed", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			f.Exec(t, "UPDATE agent_task_queue SET status=$2 WHERE id=$1", task, state)
			observed := f.request(t, "GET", path, nil, 200, headers...)
			if len(observed["allowed_actions"].([]any)) != 0 {
				t.Fatalf("inactive task retained write controls: %v", observed)
			}
			denied := f.request(t, "POST", path+"/accept", map[string]any{"version": observed["version"], "node_id": "a", "round": 1, "issue_revision": 1}, 403, headers...)
			if denied["code"] != "workflow_task_context_required" {
				t.Fatalf("wrong context rejection: %v", denied)
			}
			ref, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(f.document)})
			if err != nil {
				t.Fatal(err)
			}
			f.request(t, "PATCH", "/references/"+f.document, map[string]any{"version": ref.Version, "name": "Expired task change"}, 403, headers...)
		})
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", task)
	foreign := f.Workspace(t, "Foreign task space", "foreign-task-"+f.ws)
	foreignRuntime := f.Runtime(t, "Foreign runtime", testutil.Cols{"workspace_id": foreign})
	foreignAgent := f.Agent(t, "Foreign Agent", foreignRuntime, testutil.Cols{"workspace_id": foreign})
	foreignIssue := f.Issue(t, "Foreign issue", testutil.Cols{"workspace_id": foreign})
	foreignTask := f.Task(t, foreignAgent, testutil.Cols{"runtime_id": foreignRuntime, "issue_id": foreignIssue, "workspace_id": foreign, "status": "running"})
	f.request(t, "POST", path+"/accept", map[string]any{}, 404, "X-Actor-Source", "task_token", "X-Task-ID", foreignTask, "X-Agent-ID", foreignAgent)
	// A task in another private chat has no authority over this document.
	unrelatedChat := f.ChatSession(t, agent, testutil.Cols{"creator_id": f.colleague})
	unrelated := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "chat_session_id": unrelatedChat, "status": "running", "originator_user_id": f.colleague, "accountable_user_id": f.colleague})
	f.request(t, "GET", path, nil, 404, "X-Actor-Source", "task_token", "X-Task-ID", unrelated, "X-Agent-ID", agent)
	f.request(t, "POST", path+"/accept", map[string]any{}, 404, "X-Actor-Source", "task_token", "X-Task-ID", unrelated, "X-Agent-ID", agent)
}
