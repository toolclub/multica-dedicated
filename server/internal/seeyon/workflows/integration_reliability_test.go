package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func TestWorkflowStorageErrorsDoNotMasqueradeAsAttachmentConflicts(t *testing.T) {
	for _, tc := range []struct {
		name string
		want int
	}{{"unrelated_unique", 500}, {"seeyon_workflow_chat_idx", 409}, {"seeyon_workflow_issue_idx", 409}} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			WriteError(w, &pgconn.PgError{Code: "23505", ConstraintName: tc.name})
			if w.Code != tc.want {
				t.Fatalf("status=%d want %d", w.Code, tc.want)
			}
		})
	}
	missing := httptest.NewRecorder()
	WriteError(missing, pgx.ErrNoRows)
	if missing.Code != 500 {
		t.Fatal("internal storage miss was exposed as resource 404")
	}
	w := httptest.NewRecorder()
	WriteError(w, Fail(409, "workflow_acceptance_required"))
	if strings.Contains(w.Body.String(), "此") || !strings.Contains(w.Body.String(), "workflow_acceptance_required") {
		t.Fatalf("error must be language neutral: %s", w.Body.String())
	}
}

func TestExecutionControlsFollowWorkspaceAccessAndFeatureSwitch(t *testing.T) {
	f, o, id, _, executor := setupOrchestration(t)
	ctx := context.Background()
	status, err := o.Status(ctx, uid(f.ws), uid(id))
	status = mustStatus(t, status, err)
	status, err = o.Confirm(ctx, uid(f.ws), uid(id), uid(f.user), status.PlanHash, false)
	status = mustStatus(t, status, err)
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, executor)
	other := f.User(t, "Participant", fmt.Sprintf("participant-%d@test.invalid", time.Now().UnixNano()))
	f.Member(t, f.ws, other, "member")
	path := "/references/" + id + "/execution"
	observed := f.request(t, "GET", path, nil, 200, "X-User-ID", other)
	if !containsExecutionAction(observed["allowed_actions"].([]any), "pause") {
		t.Fatalf("visible member lost workflow controls: %v", observed)
	}
	paused := f.request(t, "POST", path+"/pause", map[string]any{"version": status.Version}, 200, "X-User-ID", other)
	resumed := f.request(t, "POST", path+"/resume", map[string]any{"version": paused["version"]}, 200, "X-User-ID", other)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
	f.request(t, "POST", path+"/pause", map[string]any{"version": resumed["version"]}, 200, "X-User-ID", other)
	f.request(t, "GET", path, nil, 200, "X-User-ID", other)
	f.request(t, "POST", path+"/confirm", map[string]any{"plan_hash": status.PlanHash}, 403, "X-User-ID", other)
}

func TestManagedIssueDeletionRequiresTerminalOrReleasedNodeAndCleansAssociation(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardIssueDelete(ctx, f.q, issue), "workflow_managed_issue_delete_forbidden")
	for _, state := range []string{NodeAccepted, NodeRetired, NodeReleased} {
		if state == NodeReleased {
			f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", str(f.issue))
			var err error
			issue, err = f.q.GetIssue(ctx, f.issue)
			if err != nil {
				t.Fatal(err)
			}
		}
		f.node.State = state
		if err := putNode(ctx, f.q, f.node); err != nil {
			t.Fatal(err)
		}
		tx, err := f.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		q := f.q.WithTx(tx)
		if err := IssueDeleted(ctx, q, issue); err != nil {
			tx.Rollback(ctx)
			t.Fatalf("%s: %v", state, err)
		}
		n, err := q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
		if err != nil {
			t.Fatal(err)
		}
		if len(n) != 1 || n[0].IssueID.Valid {
			t.Fatalf("%s retained binding: %+v", state, n)
		}
		tx.Rollback(ctx)
	}
}

func TestManagedDonePreservesHumanAndAgentAcceptanceBoundary(t *testing.T) {
	for _, agent := range []bool{false, true} {
		t.Run(fmt.Sprint(agent), func(t *testing.T) {
			f := setupManagedGuard(t)
			ctx := context.Background()
			f.node.State = NodeRunning
			if err := putNode(ctx, f.q, f.node); err != nil {
				t.Fatal(err)
			}
			issue, err := f.q.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{WorkspaceID: uid(f.ws), ID: f.issue, Status: "done"})
			if err != nil {
				t.Fatal(err)
			}
			source := pgtype.UUID{}
			if agent {
				source = f.issue
			}
			if err := recordManagedDelivery(ctx, f.q, issue, source); err != nil {
				t.Fatal(err)
			}
			n, err := f.q.SeeyonGetWorkflowExecutionNodeForIssue(ctx, db.SeeyonGetWorkflowExecutionNodeForIssueParams{WorkspaceID: uid(f.ws), IssueID: f.issue})
			if err != nil {
				t.Fatal(err)
			}
			want := NodeAccepted
			if agent {
				want = NodeReview
			}
			if n.State != want {
				t.Fatalf("state=%s want %s", n.State, want)
			}
		})
	}
}

func TestManagedGraphAssociationProjectionDoesNotMutateDocument(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := DecodeGraph(d.Graph)
	if err != nil {
		t.Fatal(err)
	}
	graph.Nodes[0].IssueID = ""
	d.Graph, _ = json.Marshal(graph)
	got, err := response(ctx, f.q, d)
	if err != nil {
		t.Fatal(err)
	}
	if got["graph"].(Graph).Nodes[0].IssueID != str(f.issue) {
		t.Fatal("managed issue not projected")
	}
	saved, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Version != d.Version {
		t.Fatal("projection changed draft version")
	}
}

func TestDeferredManagedTaskBindsRunInInsertTransaction(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := WithManagedOperation(context.Background(), WorkflowOperation{DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: f.node.DispatchEpoch, Kind: "start"})
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	p := db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: f.agent, RuntimeID: f.runtime, IssueID: f.issue, OriginatorUserID: uid(f.user), AccountableUserID: uid(f.user)}
	deferred := db.CreateDeferredChannelIssueTaskParams{ID: p.ID, AgentID: p.AgentID, RuntimeID: p.RuntimeID, IssueID: p.IssueID, OriginatorUserID: p.OriginatorUserID, AccountableUserID: p.AccountableUserID, FireAt: pgtype.Timestamptz{Time: time.Now().Add(time.Minute), Valid: true}}
	task, err := CreateManagedDeferredAgentTask(ctx, f.q.WithTx(tx), p, deferred)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != "deferred" {
		t.Fatalf("status=%s", task.Status)
	}
	run, err := f.q.WithTx(tx).SeeyonGetWorkflowRun(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if run.DocumentID != f.document || run.NodeID != "work" || run.Round != 1 {
		t.Fatalf("binding=%+v", run)
	}
}

func TestIssueFactsEndpointFiltersWorkspaceAndRejectsMachineIdentity(t *testing.T) {
	f := setupAPI(t)
	foreign := setupAPI(t)
	own := f.Issue(t, "Own visible task")
	other := foreign.Issue(t, "Other workspace task")
	body := map[string]any{"issue_ids": []string{own, other}}
	req := httptest.NewRequest("POST", "/api/seeyon/workflows/issue-facts", strings.NewReader(fmt.Sprintf(`{"issue_ids":[%q,%q]}`, own, other)))
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var rows []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["id"] != own {
		t.Fatalf("facts=%v", rows)
	}
	f.request(t, "POST", "/issue-facts", body, 403, "X-Actor-Source", "task_token")
}

func TestExecutionTaskActionsMatchAccessibleCollaborationContexts(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", str(d.IssueID), str(f.agent))
	coordinator := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(d.IssueID), "runtime_id": str(f.runtime), "originator_user_id": f.user, "accountable_user_id": f.user, "status": "running"})
	child := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "originator_user_id": f.user, "accountable_user_id": f.user, "status": "running"})
	if _, err := f.q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{TaskID: uid(child), WorkspaceID: uid(f.ws), DocumentID: f.document, Revision: 1, Text: "Inherited plan"}); err != nil {
		t.Fatal(err)
	}
	reader := f.User(t, "Reader", fmt.Sprintf("task-reader-%d@test.invalid", time.Now().UnixNano()))
	f.Member(t, f.ws, reader, "member")
	unrelated := f.Task(t, str(f.agent), testutil.Cols{"runtime_id": str(f.runtime), "originator_user_id": reader, "accountable_user_id": reader, "status": "running"})
	if _, err := f.q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{TaskID: uid(unrelated), WorkspaceID: uid(f.ws), DocumentID: f.document, Revision: 1, Text: "Selected visible plan"}); err != nil {
		t.Fatal(err)
	}
	if err := f.q.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: uid(child), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	f.node.State = NodeReview
	f.Exec(t, "UPDATE issue SET status='in_review' WHERE id=$1", str(f.issue))
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	g, err := DecodeGraph(d.Graph)
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes[0].RequiresConfirmation = true
	raw, _ := json.Marshal(g)
	f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2 WHERE document_id=$1", str(f.document), raw)
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, nil)
	path := "/references/" + str(f.document) + "/execution"
	for _, task := range []string{coordinator, child, unrelated} {
		headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", str(f.agent)}
		status := f.request(t, "GET", path, nil, 200, headers...)
		if !containsExecutionAction(status["allowed_actions"].([]any), "pause") {
			t.Fatalf("accessible task lost controls: %v", status)
		}
		for _, node := range status["nodes"].([]any) {
			if !containsExecutionAction(node.(map[string]any)["allowed_actions"].([]any), "accept") {
				t.Fatalf("reviewed node lost Agent acceptance: %v", node)
			}
		}
		f.request(t, "POST", path+"/reconcile", map[string]any{}, 200, headers...)
	}
}

func TestTaskCredentialsCannotDeleteDetachOrRestoreReference(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", str(d.IssueID), str(f.agent))
	task := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(d.IssueID), "runtime_id": str(f.runtime), "originator_user_id": f.user, "accountable_user_id": f.user})
	path := "/references/" + str(f.document)
	headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", str(f.agent)}
	f.request(t, "DELETE", fmt.Sprintf("%s?version=%d", path, d.Version), nil, 403, headers...)
	f.request(t, "POST", path+"/detach", map[string]any{"version": d.Version, "issue_id": str(d.IssueID)}, 403, headers...)
	f.Exec(t, "UPDATE seeyon_workflow_document SET deleted_at=now() WHERE id=$1", str(f.document))
	f.request(t, "POST", path+"/restore", map[string]any{"version": d.Version}, 403, headers...)
}

func TestRetiredAndReleasedIssueEditsUseOrdinaryStatusRules(t *testing.T) {
	for _, state := range []string{NodeRetired, NodeReleased} {
		t.Run(state, func(t *testing.T) {
			f := setupManagedGuard(t)
			ctx := context.Background()
			f.node.State = state
			if err := putNode(ctx, f.q, f.node); err != nil {
				t.Fatal(err)
			}
			issue, err := f.q.GetIssue(ctx, f.issue)
			if err != nil {
				t.Fatal(err)
			}
			for _, status := range []string{"cancelled", "done"} {
				tx, err := f.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				q := f.q.WithTx(tx)
				p := db.UpdateIssueParams{ID: issue.ID, Status: pgtype.Text{String: status, Valid: true}, AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID, ProjectID: issue.ProjectID, ParentIssueID: issue.ParentIssueID}
				if err := GuardIssueUpdate(ctx, q, p); err != nil {
					tx.Rollback(ctx)
					t.Fatalf("%s: %v", status, err)
				}
				updated, err := q.UpdateIssue(ctx, p)
				if err != nil {
					tx.Rollback(ctx)
					t.Fatal(err)
				}
				if updated.Status != status {
					t.Fatal(updated.Status)
				}
				tx.Rollback(ctx)
			}
		})
	}
}

func TestPrivateChatCannotAdoptAnotherOwnersIssueReference(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	other := f.User(t, "Other member", fmt.Sprintf("private-owner-%d@test.invalid", time.Now().UnixNano()))
	f.Member(t, f.ws, other, "member")
	chat := f.ChatSession(t, str(f.agent), testutil.Cols{"creator_id": other})
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	selected := WithSelection(ctx, str(d.ID), d.ActiveRevision.Int32, other)
	guardCode(t, Capture(selected, f.q.WithTx(tx), uid(f.ws), uid(other), uid(chat), pgtype.UUID{}, pgtype.UUID{}), "workflow_not_found")
}

func TestConfirmedExecutionProjectCannotChangeBeforeParentCreation(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	f.Exec(t, "UPDATE seeyon_workflow_document SET issue_id=NULL,project_locked=false WHERE id=$1", str(f.document))
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	other := f.Project(t, "Other project")
	refused := f.request(t, "PATCH", "/references/"+str(f.document), map[string]any{"version": d.Version, "project_id": other}, 409)
	if refused["code"] != "workflow_project_locked" {
		t.Fatal(refused)
	}
}

func TestTemplatesCannotBindProjectsOrInvalidatePublishedRevision(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	f.request(t, "POST", "/templates", map[string]any{"name": "Template", "graph": f.graph(), "project_id": f.project}, 422)
	d := f.request(t, "POST", "/templates", map[string]any{"name": "Template", "graph": f.graph()}, 201)
	path := "/templates/" + d["id"].(string)
	d = f.request(t, "POST", path+"/publish", map[string]any{"version": version(d)}, 200)
	f.request(t, "PATCH", path, map[string]any{"version": version(d), "project_id": f.project}, 422)
	d = f.request(t, "GET", path, nil, 200)
	if d["published"] != true || d["active_revision"] == nil {
		t.Fatalf("published revision lost: %v", d)
	}
}

func TestDeletedAcceptedAndReleasedDonePredecessorsRemainClaimable(t *testing.T) {
	for _, state := range []string{NodeAccepted, NodeReleased} {
		t.Run(state, func(t *testing.T) {
			f := setupManagedGuard(t)
			ctx := context.Background()
			d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
			if err != nil {
				t.Fatal(err)
			}
			predecessor := f.Issue(t, "Accepted predecessor", testutil.Cols{"parent_issue_id": str(d.IssueID), "status": "done", "project_id": f.project, "assignee_type": "member", "assignee_id": f.user})
			graph := Graph{Nodes: []Node{{ID: "before", Title: "Before", Assignee: &Assignee{Type: "member", ID: f.user}, IssueID: predecessor}, {ID: "work", Title: "Work", Assignee: &Assignee{Type: "agent", ID: str(f.agent)}, IssueID: str(f.issue)}}, Edges: []Edge{{ID: "before-work", Source: "before", Target: "work", Kind: "dependency"}}}
			raw, _ := json.Marshal(graph)
			f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", str(f.document), raw, SemanticPlanHash(uid(f.project), graph))
			if err := putNode(ctx, f.q, db.SeeyonWorkflowNode{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "before", Round: 1, State: state, IssueID: uid(predecessor), AcceptedIssueRevision: 1, InputRounds: []byte("{}")}); err != nil {
				t.Fatal(err)
			}
			f.node.InputRounds = []byte(`{"before":1}`)
			if err := putNode(ctx, f.q, f.node); err != nil {
				t.Fatal(err)
			}
			taskID := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "originator_user_id": f.user, "accountable_user_id": f.user})
			if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(taskID), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
				t.Fatal(err)
			}
			tx, err := f.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			q := f.q.WithTx(tx)
			issue, err := q.GetIssue(ctx, uid(predecessor))
			if err != nil {
				t.Fatal(err)
			}
			if err := IssueDeleted(ctx, q, issue); err != nil {
				t.Fatal(err)
			}
			if err := q.DeleteIssue(ctx, db.DeleteIssueParams{WorkspaceID: uid(f.ws), ID: issue.ID}); err != nil {
				t.Fatal(err)
			}
			task, err := q.GetAgentTask(ctx, uid(taskID))
			if err != nil {
				t.Fatal(err)
			}
			if err := GuardManagedTaskClaim(ctx, q, task); err != nil {
				t.Fatalf("%s predecessor blocked claim: %v", state, err)
			}
		})
	}
}

func TestInactiveWorkerCannotDeleteAcceptedWorkflowIssue(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	f.node.State = NodeAccepted
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	task := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "originator_user_id": f.user, "accountable_user_id": f.user})
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardIssueDelete(WithTaskSelection(ctx, task), f.q, issue), "workflow_task_context_required")
	if err := GuardIssueDelete(ctx, f.q, issue); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateCoordinatorChatCannotBorrowAnotherMembersTaskIdentity(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	reader := f.User(t, "Chat reader", fmt.Sprintf("chat-reader-%d@test.invalid", time.Now().UnixNano()))
	f.Member(t, f.ws, reader, "member")
	chat := f.ChatSession(t, str(f.agent))
	f.Exec(t, "UPDATE seeyon_workflow_document SET issue_id=NULL,chat_session_id=$2 WHERE id=$1", str(f.document), chat)
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{f.user, reader} {
		task := f.Task(t, str(f.agent), testutil.Cols{"chat_session_id": chat, "runtime_id": str(f.runtime), "originator_user_id": user, "accountable_user_id": user, "status": "running"})
		allowed := taskMayEditReference(ctx, f.q, uid(task), d)
		if allowed != (user == f.user) {
			t.Fatalf("user=%s mayEdit=%t", user, allowed)
		}
	}
}

func TestInvisibleWorkflowIssueLinksReturnNotFound(t *testing.T) {
	f := setupAPI(t)
	foreign := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parent := f.Issue(t, "Own parent")
	hidden := foreign.Issue(t, "Hidden foreign issue")
	graph := f.graph()
	graph.Nodes[0].IssueID = hidden
	f.request(t, "POST", "/references", map[string]any{"name": "Hidden binding", "graph": graph, "issue_id": parent}, 404)
}

func TestAcceptedIssueDeleteAndReplanFollowDocumentBeforeNodeLockOrder(t *testing.T) {
	f := setupManagedGuard(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f.node.State = NodeAccepted
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := DecodeGraph(d.Graph)
	if err != nil {
		t.Fatal(err)
	}
	graph.Nodes[0].Title = "Replanned delivery"
	raw, _ := json.Marshal(graph)
	f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1 AND revision=$3", str(f.document), raw, d.ActiveRevision.Int32)
	replan, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer replan.Rollback(context.Background())
	rq := f.q.WithTx(replan)
	if _, err := rq.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document}); err != nil {
		t.Fatal(err)
	}
	deletion, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer deletion.Rollback(context.Background())
	dq := f.q.WithTx(deletion)
	issue, err := dq.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() {
		if _, err := dq.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: f.issue}); err != nil {
			deleted <- err
			return
		}
		err := IssueDeleted(ctx, dq, issue)
		if err == nil {
			err = dq.DeleteIssue(ctx, db.DeleteIssueParams{WorkspaceID: uid(f.ws), ID: f.issue})
		}
		deleted <- err
	}()
	// Observe the real server-side wait before asking confirmation to acquire
	// execution/node locks; the old node-first deletion creates a deadlock here.
	for {
		var waiting bool
		if err := f.Pool.QueryRow(ctx, "SELECT $1::integer=ANY(pg_blocking_pids($2::integer))", int32(replan.Conn().PgConn().PID()), int32(deletion.Conn().PgConn().PID())).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-deleted:
			t.Fatalf("delete did not wait for document: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := ConfirmInTransaction(ctx, rq, uid(f.ws), f.document, uid(f.user), SemanticPlanHash(uid(f.project), graph), false); err != nil {
		t.Fatalf("concurrent replan failed: %v", err)
	}
	if err := replan.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-deleted:
		guardCode(t, err, "workflow_managed_issue_delete_forbidden")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := f.q.GetIssue(ctx, f.issue); err != nil {
		t.Fatalf("replanned Issue was deleted: %v", err)
	}
}

func TestHTTPReconcileRevivesAbandonedForVersionedAccessibleCallers(t *testing.T) {
	for _, caller := range []string{"member", "agent"} {
		t.Run(caller, func(t *testing.T) {
			f := setupManagedGuard(t)
			ctx := context.Background()
			execution, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
			if err != nil {
				t.Fatal(err)
			}
			doc, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
			if err != nil {
				t.Fatal(err)
			}
			graph, err := DecodeGraph(execution.Graph)
			if err != nil {
				t.Fatal(err)
			}
			op := WorkflowOperation{Key: "abandoned-start", DispatchEpoch: 1, WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, Kind: "start", IssueID: f.issue, Node: graph.Nodes[0], PlanHash: execution.PlanHash, OriginatorID: uid(f.user)}
			payload, _ := json.Marshal(op)
			if _, err := f.q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: uid(f.ws), DocumentID: f.document, OperationKey: op.Key, NodeID: op.NodeID, Round: 1, Kind: op.Kind, Payload: payload}); err != nil {
				t.Fatal(err)
			}
			f.Exec(t, "UPDATE seeyon_workflow_operation SET state='abandoned',attempts=10,result=$3 WHERE document_id=$1 AND operation_key=$2", str(f.document), op.Key, []byte(`{"receipt":"preserved"}`))
			member := f.User(t, "Recovering participant", fmt.Sprintf("recover-participant-%d@test.invalid", time.Now().UnixNano()))
			f.Member(t, f.ws, member, "member")
			headers := []string{"X-User-ID", member}
			if caller == "agent" {
				task := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(doc.IssueID), "runtime_id": str(f.runtime), "originator_user_id": member, "accountable_user_id": member, "status": "running"})
				headers = []string{"X-Actor-Source", "task_token", "X-Task-ID", task, "X-Agent-ID", str(f.agent)}
			}
			RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, nil)
			path := "/references/" + str(f.document) + "/execution/reconcile"
			assertAbandoned := func() {
				t.Helper()
				row, err := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: uid(f.ws), DocumentID: f.document, OperationKey: op.Key})
				if err != nil || row.State != "abandoned" || row.Attempts != 10 {
					t.Fatalf("implicit or stale request changed retry receipt: %+v %v", row, err)
				}
			}
			f.request(t, "POST", path, map[string]any{}, 200, headers...)
			assertAbandoned()
			f.request(t, "POST", path, map[string]any{"version": execution.Version + 1}, 409, headers...)
			assertAbandoned()
			f.request(t, "POST", path, map[string]any{"version": execution.Version}, 200, headers...)
			row, err := f.q.SeeyonGetWorkflowOperation(ctx, db.SeeyonGetWorkflowOperationParams{WorkspaceID: uid(f.ws), DocumentID: f.document, OperationKey: op.Key})
			if err != nil {
				t.Fatal(err)
			}
			if row.State != "pending" || row.Attempts != 10 || !strings.Contains(string(row.Result), "preserved") {
				t.Fatalf("explicit accessible recovery changed fencing receipt: %+v", row)
			}
		})
	}
}

func TestDispatchEpochFencesOldDerivedCallbacksAfterReleaseAndRetirement(t *testing.T) {
	for _, state := range []string{NodeRunning, NodeReleased, NodeRetired} {
		t.Run(state, func(t *testing.T) {
			f := setupManagedGuard(t)
			ctx := context.Background()
			old := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "failed"})
			if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(old), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
				t.Fatal(err)
			}
			f.node.DispatchEpoch = 2
			f.node.State = state
			if err := putNode(ctx, f.q, f.node); err != nil {
				t.Fatal(err)
			}
			unbound := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime)})
			tx, err := f.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			q := f.q.WithTx(tx)
			_, err = UpdateDerivedIssueStatus(ctx, q, db.UpdateIssueStatusParams{WorkspaceID: uid(f.ws), ID: f.issue, Status: "todo", SourceTaskID: uid(old)})
			guardCode(t, err, "workflow_stale_dispatch")
			issue, err := q.GetIssue(ctx, f.issue)
			if err != nil {
				t.Fatal(err)
			}
			p := db.UpdateIssueParams{ID: f.issue, AssigneeType: issue.AssigneeType, AssigneeID: issue.AssigneeID, ProjectID: issue.ProjectID, ParentIssueID: issue.ParentIssueID, SourceTaskID: uid(old)}
			guardCode(t, GuardManagedIssueUpdate(ctx, q, issue, p), "workflow_stale_dispatch")
			p.SourceTaskID = pgtype.UUID{}
			staleOperation := WithManagedOperation(ctx, WorkflowOperation{DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1, Kind: "start"})
			guardCode(t, GuardManagedIssueUpdate(staleOperation, q, issue, p), "workflow_stale_dispatch")
			guardCode(t, GuardManagedRerun(staleOperation, q, issue), "workflow_stale_dispatch")
			if state != NodeRunning {
				p.SourceTaskID = uid(unbound)
				if err := GuardManagedIssueUpdate(ctx, q, issue, p); err != nil {
					t.Fatalf("ordinary unbound task rejected: %v", err)
				}
			}
		})
	}
}

func TestLegacyIssueDeletionRepairsDraftAndAppliedLinksIndependently(t *testing.T) {
	for _, mode := range []string{"both", "active_only", "draft_only"} {
		t.Run(mode, func(t *testing.T) {
			f := setupAPI(t)
			ctx := context.Background()
			f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
			parent := f.Issue(t, "Legacy parent")
			child := f.Issue(t, "Legacy child", testutil.Cols{"parent_issue_id": parent, "project_id": f.project})
			graph := f.graph()
			if mode != "draft_only" {
				graph.Nodes[0].IssueID = child
			}
			doc := f.request(t, "POST", "/references", map[string]any{"name": "Legacy reference", "graph": graph, "issue_id": parent}, 201)
			id := doc["id"].(string)
			f.Exec(t, "UPDATE seeyon_workflow_document SET orchestration_required=false WHERE id=$1", id)
			doc = f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(doc)}, 200)
			historical := int32(doc["active_revision"].(float64))
			draft := graph
			draft.Nodes = append([]Node(nil), graph.Nodes...)
			draft.Nodes[1].Description = "Pending draft changes stay private"
			if mode == "active_only" {
				draft.Nodes[0].IssueID = ""
			}
			if mode == "draft_only" {
				draft.Nodes[0].IssueID = child
			}
			doc = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(doc), "graph": draft}, 200)
			// Moving a legacy child used to make ancestor-only discovery miss its link.
			if mode != "both" {
				f.Exec(t, "UPDATE issue SET parent_issue_id=NULL WHERE id=$1", child)
			}
			issue, err := f.q.GetIssue(ctx, uid(child))
			if err != nil {
				t.Fatal(err)
			}
			tx, err := f.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			q := f.q.WithTx(tx)
			if _, err := q.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: issue.ID}); err != nil {
				tx.Rollback(ctx)
				t.Fatal(err)
			}
			if err := IssueDeleted(ctx, q, issue); err != nil {
				tx.Rollback(ctx)
				t.Fatal(err)
			}
			if err := q.DeleteIssue(ctx, db.DeleteIssueParams{WorkspaceID: uid(f.ws), ID: issue.ID}); err != nil {
				tx.Rollback(ctx)
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			saved, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: uid(id)})
			if err != nil {
				t.Fatal(err)
			}
			cleaned, err := DecodeGraph(saved.Graph)
			if err != nil {
				t.Fatal(err)
			}
			if cleaned.Nodes[0].IssueID != "" || cleaned.Nodes[1].Description != draft.Nodes[1].Description {
				t.Fatalf("draft repair lost edits: %+v", cleaned)
			}
			active, err := f.q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: uid(id), Revision: saved.ActiveRevision.Int32})
			if err != nil {
				t.Fatal(err)
			}
			applied, err := DecodeGraph(active.Graph)
			if err != nil {
				t.Fatal(err)
			}
			if applied.Nodes[0].IssueID != "" || applied.Nodes[1].Description != graph.Nodes[1].Description {
				t.Fatalf("draft edits were published during repair: %+v", applied)
			}
			previous, err := f.q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: uid(id), Revision: historical})
			if err != nil {
				t.Fatal(err)
			}
			oldGraph, err := DecodeGraph(previous.Graph)
			if err != nil {
				t.Fatal(err)
			}
			if oldGraph.Nodes[0].IssueID != graph.Nodes[0].IssueID {
				t.Fatal("historical revision mutated")
			}
			doc = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": saved.Version, "graph": cleaned}, 200)
			f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(doc)}, 200)
			runtime := f.Runtime(t, "Legacy context runtime")
			agent := f.Agent(t, "Legacy context agent", runtime)
			task := f.Task(t, agent, testutil.Cols{"issue_id": parent, "runtime_id": runtime, "originator_user_id": f.user, "accountable_user_id": f.user})
			row, err := f.q.GetAgentTask(ctx, uid(task))
			if err != nil {
				t.Fatal(err)
			}
			text, err := TaskContext(ctx, f.q, row)
			if err != nil {
				t.Fatalf("legacy context remains broken: %v", err)
			}
			if text == "" || strings.Contains(text, child) {
				t.Fatalf("context retains deleted Issue: %s", text)
			}
			if f.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", id) != 0 {
				t.Fatal("legacy reference converted to managed execution")
			}
		})
	}
}

func TestCurrentDispatchEpochAllowsSquadLeaderAndDelegatedWorker(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	squad := f.Squad(t, "Current dispatch squad", str(f.agent))
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := DecodeGraph(d.Graph)
	if err != nil {
		t.Fatal(err)
	}
	graph.Nodes[0].Assignee = &Assignee{Type: "squad", ID: squad}
	raw, _ := json.Marshal(graph)
	f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", str(f.document), raw, SemanticPlanHash(uid(f.project), graph))
	f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", str(f.document), raw)
	f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1 AND revision=$3", str(f.document), raw, d.ActiveRevision.Int32)
	f.Exec(t, "UPDATE issue SET assignee_type='squad',assignee_id=$2 WHERE id=$1", str(f.issue), squad)
	leader := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "squad_id": squad, "is_leader_task": true, "status": "running"})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(leader), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 2}); err != nil {
		t.Fatal(err)
	}
	f.node.DispatchEpoch = 2
	f.node.State = NodeRunning
	f.node.RunID = uid(leader)
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	leaderTask, err := f.q.GetAgentTask(ctx, uid(leader))
	if err != nil {
		t.Fatal(err)
	}
	if err := GuardManagedTaskClaim(ctx, f.q, leaderTask); err != nil {
		t.Fatalf("current leader rejected: %v", err)
	}
	runtime := f.Runtime(t, "Squad worker runtime")
	worker := f.Agent(t, "Squad worker", runtime)
	child := f.Issue(t, "Delegated squad Issue", testutil.Cols{"parent_issue_id": str(f.issue), "project_id": f.project, "assignee_type": "agent", "assignee_id": worker, "status": "todo"})
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := f.q.WithTx(tx)
	delegated, err := CreateManagedAgentTask(ctx, q, db.CreateAgentTaskParams{ID: dbid.NewV7(), AgentID: uid(worker), RuntimeID: uid(runtime), IssueID: uid(child), OriginatorUserID: uid(f.user), AccountableUserID: uid(f.user), DelegatedFromTaskID: uid(leader)})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := q.SeeyonGetWorkflowRun(ctx, delegated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if binding.DispatchEpoch != 2 {
		t.Fatalf("delegation adopted wrong epoch: %+v", binding)
	}
	if err := GuardManagedTaskClaim(ctx, q, delegated); err != nil {
		t.Fatalf("current delegated worker rejected: %v", err)
	}
}

func TestAnotherMemberCanAuthorizeChangedPlanWithOwnIdentity(t *testing.T) {
	f, o, id, graph, executor := setupOrchestration(t)
	ctx := context.Background()
	original, err := o.Status(ctx, uid(f.ws), uid(id))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Confirm(ctx, uid(f.ws), uid(id), uid(f.user), original.PlanHash, true); err != nil {
		t.Fatal(err)
	}
	before, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: uid(id)})
	if err != nil {
		t.Fatal(err)
	}
	member := f.User(t, "Another member", fmt.Sprintf("other-confirm-member-%d@test.invalid", time.Now().UnixNano()))
	f.Member(t, f.ws, member, "member")
	doc := f.request(t, "GET", "/references/"+id, nil, 200, "X-User-ID", member)
	graph.Nodes[0].Title = "A participant proposed a revised delivery"
	doc = f.request(t, "PATCH", "/references/"+id, map[string]any{"version": version(doc), "graph": graph}, 200, "X-User-ID", member)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(doc)}, 200, "X-User-ID", member)
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, executor)
	path := "/references/" + id + "/execution"
	current := f.request(t, "GET", path, nil, 200, "X-User-ID", member)
	f.request(t, "POST", path+"/confirm", map[string]any{"plan_hash": current["plan_hash"]}, 200, "X-User-ID", member, "X-Confirm-Credential-Sharing", "1")
	if err := o.advancePlanUpdate(ctx, uid(f.ws), uid(id)); err != nil {
		t.Fatal(err)
	}
	after, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: uid(id)})
	if err != nil {
		t.Fatal(err)
	}
	if after.PlanHash != current["plan_hash"] || before.ConfirmedBy != uid(f.user) || after.ConfirmedBy != uid(member) || !after.CredentialSharingConfirmed {
		t.Fatalf("explicit participant authorization did not preserve the plan and use its own identity: %+v", after)
	}
	if f.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", id) != 1 {
		t.Fatal("participant confirmation duplicated execution")
	}
}

func TestIssueDeletionCannotDowngradeBoundTaskIntoOrdinaryTask(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	f.node.State = NodeAccepted
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	task := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "completed"})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(task), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("deleted-issue-token-%d", time.Now().UnixNano())
	f.Insert(t, "task_token", testutil.Cols{"token_hash": hash, "task_id": task, "agent_id": str(f.agent), "workspace_id": f.ws, "user_id": f.user, "expires_at": time.Now().Add(time.Hour)})
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := f.q.WithTx(tx)
	issue, err := q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: f.issue}); err != nil {
		t.Fatal(err)
	}
	if err := IssueDeleted(ctx, q, issue); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteIssue(ctx, db.DeleteIssueParams{WorkspaceID: uid(f.ws), ID: f.issue}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetAgentTask(ctx, uid(task)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("deleted Issue retained a bound task: %v", err)
	}
	if _, err := q.GetTaskTokenByHash(ctx, hash); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("deleted Issue retained a valid token: %v", err)
	}
}

func TestChatDeletionRevokesOnlyBoundWorkflowTokensBeforeClearingRuns(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	chat := f.ChatSession(t, str(f.agent))
	hashes := []string{}
	tasks := []string{}
	for i := 0; i < 2; i++ {
		task := f.Task(t, str(f.agent), testutil.Cols{"chat_session_id": chat, "runtime_id": str(f.runtime), "status": "completed"})
		tasks = append(tasks, task)
		hash := fmt.Sprintf("deleted-chat-token-%d-%d", time.Now().UnixNano(), i)
		hashes = append(hashes, hash)
		f.Insert(t, "task_token", testutil.Cols{"token_hash": hash, "task_id": task, "agent_id": str(f.agent), "workspace_id": f.ws, "user_id": f.user, "expires_at": time.Now().Add(time.Hour)})
		if i == 0 {
			if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(task), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
				t.Fatal(err)
			}
		}
	}
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := f.q.WithTx(tx)
	if err := ChatDeleted(ctx, q, uid(f.ws), uid(chat)); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteChatSession(ctx, db.DeleteChatSessionParams{WorkspaceID: uid(f.ws), ID: uid(chat)}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetAgentTask(ctx, uid(tasks[0])); err != nil {
		t.Fatalf("chat task history should survive: %v", err)
	}
	if _, err := q.GetTaskTokenByHash(ctx, hashes[0]); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cleared binding retained valid token: %v", err)
	}
	// Both tasks have completed. Their tokens cannot authenticate, even if a row remains.
	if _, err := q.GetTaskTokenByHash(ctx, hashes[1]); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("terminal task retained valid token: %v", err)
	}
	for i, hash := range hashes {
		var stored bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM task_token WHERE token_hash=$1)", hash).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if stored != (i == 1) {
			t.Fatalf("token %d stored=%v, expected only ordinary history to remain", i, stored)
		}
	}
}
