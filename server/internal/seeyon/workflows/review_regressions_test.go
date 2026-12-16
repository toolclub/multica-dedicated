package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestDisabledWorkflowDocumentsRejectEveryMutationAndRemainReadable(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
	path := "/references/" + str(f.document)
	f.request(t, "GET", path, nil, 200)
	for _, action := range []string{"apply", "publish", "unpublish", "bind", "detach", "restore"} {
		t.Run(action, func(t *testing.T) {
			refused := f.request(t, "POST", path+"/"+action, map[string]any{"version": d.Version, "issue_id": str(d.IssueID)}, 403)
			if refused["code"] != "workflow_disabled" {
				t.Fatal(refused)
			}
		})
	}
	f.request(t, "PATCH", path, map[string]any{"version": d.Version, "name": "Forbidden edit"}, 403)
	f.request(t, "DELETE", fmt.Sprintf("%s?version=%d", path, d.Version), nil, 403)
	after, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	if after.Version != d.Version || after.DeletedAt.Valid || after.ActiveRevision != d.ActiveRevision || after.Name != d.Name {
		t.Fatal("disabled mutation changed document")
	}
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, nil)
	execution, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	f.request(t, "POST", path+"/execution/pause", map[string]any{"version": execution.Version}, 200)
}

func TestReleasedMainIssueNeedsRealCompletionAndSettledRunsBeforeDeletion(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	f.node.State = NodeReleased
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	issue, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardIssueDelete(ctx, f.q, issue), "workflow_released_issue_delete_requires_done")
	f.Exec(t, "UPDATE issue SET status='cancelled' WHERE id=$1", str(f.issue))
	issue, err = f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardIssueDelete(ctx, f.q, issue), "workflow_released_issue_delete_requires_done")
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", str(f.issue))
	task := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "running"})
	issue, err = f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardIssueDelete(ctx, f.q, issue), "workflow_released_issue_delete_requires_done")
	f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := f.q.WithTx(tx)
	if _, err := q.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: f.issue}); err != nil {
		t.Fatal(err)
	}
	if err := IssueDeleted(ctx, q, issue); err != nil {
		t.Fatal(err)
	}
	nodes, err := q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].IssueID.Valid || nodes[0].AcceptedIssueRevision < 1 {
		t.Fatal("completed released deletion lost acceptance evidence")
	}
}

func TestSquadLeaderCanDeleteNestedIssueWithoutCoordinatorAuthority(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	f.node.State = NodeRunning
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	source := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(f.issue), "runtime_id": str(f.runtime), "status": "running"})
	if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{WorkspaceID: uid(f.ws), DocumentID: f.document, TaskID: uid(source), NodeID: f.node.NodeID, Round: f.node.Round, DispatchEpoch: f.node.DispatchEpoch}); err != nil {
		t.Fatal(err)
	}
	child := f.Issue(t, "Delegated child", testutil.Cols{"parent_issue_id": str(f.issue), "project_id": f.project})
	grandchild := f.Issue(t, "Delegated grandchild", testutil.Cols{"parent_issue_id": child, "project_id": f.project})
	scoped := WithTaskSelection(ctx, source)
	for _, id := range []string{child, grandchild} {
		issue, err := f.q.GetIssue(ctx, uid(id))
		if err != nil {
			t.Fatal(err)
		}
		if err := GuardIssueDelete(scoped, f.q, issue); err != nil {
			t.Fatalf("nested deletion rejected: %v", err)
		}
		tx, err := f.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		q := f.q.WithTx(tx)
		if _, err := q.LockIssueForDelete(scoped, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: issue.ID}); err != nil {
			t.Fatal(err)
		}
		if err := IssueDeleted(scoped, q, issue); err != nil {
			tx.Rollback(ctx)
			t.Fatalf("nested delete transaction rejected: %v", err)
		}
		tx.Rollback(ctx)
	}
	root, err := f.q.GetIssue(ctx, f.issue)
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, GuardIssueDelete(ctx, f.q, root), "workflow_managed_issue_delete_forbidden")
}

func TestActiveWorkflowTaskCanRetryBlockedAttempt(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", str(d.IssueID), str(f.agent))
	source := f.Task(t, str(f.agent), testutil.Cols{"issue_id": str(d.IssueID), "runtime_id": str(f.runtime), "originator_user_id": f.user, "accountable_user_id": f.user, "status": "running"})
	f.node.State = NodeBlocked
	if err := putNode(ctx, f.q, f.node); err != nil {
		t.Fatal(err)
	}
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, nil)
	headers := []string{"X-Actor-Source", "task_token", "X-Task-ID", source, "X-Agent-ID", str(f.agent)}
	path := "/references/" + str(f.document) + "/execution"
	state := f.request(t, "GET", path, nil, 200, headers...)
	for _, row := range state["nodes"].([]any) {
		if !containsExecutionAction(row.(map[string]any)["allowed_actions"].([]any), "retry") {
			t.Fatalf("active participant lost retry: %v", row)
		}
	}
	f.request(t, "POST", path+"/retry", map[string]any{"version": state["version"], "node_id": "work"}, 200, headers...)
	nodes, err := f.q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: uid(f.ws), DocumentID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	if nodes[0].DispatchEpoch != f.node.DispatchEpoch+1 || nodes[0].State != NodeReady || nodes[0].Round != f.node.Round {
		t.Fatal("authorized retry did not preserve the round and advance dispatch")
	}
}

func TestMachineAcceptChecksExecutionAndNodeState(t *testing.T) {
	for _, sourceKind := range []string{"chat", "parent_issue"} {
		for _, confirmed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/confirmed=%t", sourceKind, confirmed), func(t *testing.T) {
				f := setupAPI(t)
				ctx := context.Background()
				f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
				runtime := f.Runtime(t, "Coordinator runtime")
				agent := f.Agent(t, "Coordinator", runtime)
				graph := f.graph()
				graph.Nodes[0].RequiresConfirmation = true
				body := map[string]any{"name": "Confirmation boundary", "graph": graph}
				taskCols := testutil.Cols{"runtime_id": runtime, "originator_user_id": f.user, "accountable_user_id": f.user, "status": "running"}
				if sourceKind == "chat" {
					chat := f.ChatSession(t, agent)
					body["chat_session_id"] = chat
					taskCols["chat_session_id"] = chat
				} else {
					parent := f.Issue(t, "Coordinator parent", testutil.Cols{"assignee_type": "agent", "assignee_id": agent})
					body["issue_id"] = parent
					taskCols["issue_id"] = parent
				}
				doc := f.request(t, "POST", "/references", body, 201)
				id := uid(doc["id"].(string))
				f.request(t, "POST", "/references/"+str(id)+"/apply", map[string]any{"version": version(doc)}, 200)
				if confirmed {
					raw, err := json.Marshal(graph)
					if err != nil {
						t.Fatal(err)
					}
					_, err = f.q.SeeyonCreateWorkflowExecution(ctx, db.SeeyonCreateWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: id, State: ExecutionActive, PlanHash: SemanticPlanHash(uid(f.project), graph), Graph: raw, ConfirmedBy: uid(f.user)})
					if err != nil {
						t.Fatal(err)
					}
					f.Cleanup(t, "DELETE FROM seeyon_workflow_execution WHERE document_id=$1", id)
				}
				source := f.Task(t, agent, taskCols)
				RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, nil)
				status, code := 409, "workflow_execution_not_confirmed"
				if confirmed {
					status, code = 404, "workflow_node_not_found"
				}
				refused := f.request(t, "POST", "/references/"+str(id)+"/execution/accept", map[string]any{"version": 1, "node_id": graph.Nodes[0].ID, "round": 1, "issue_revision": 1}, status,
					"X-Actor-Source", "task_token", "X-Task-ID", source, "X-Agent-ID", agent)
				if refused["code"] != code {
					t.Fatalf("accept code = %v, want %s", refused["code"], code)
				}
				execution, err := f.q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: id})
				if !confirmed && !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("refused accept created execution: %+v / %v", execution, err)
				}
				if confirmed && (err != nil || execution.State != ExecutionActive || execution.Version != 1) {
					t.Fatalf("refused accept changed execution: %+v / %v", execution, err)
				}
				var operations int
				if err := f.Pool.QueryRow(ctx, "SELECT count(*) FROM seeyon_workflow_operation WHERE workspace_id=$1 AND document_id=$2", uid(f.ws), id).Scan(&operations); err != nil {
					t.Fatal(err)
				}
				if operations != 0 {
					t.Fatalf("refused accept created %d operations", operations)
				}
			})
		}
	}
}

func TestPrivateChatReferenceReadExpansionDoesNotGrantDocumentEdits(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	chat := f.ChatSession(t, str(f.agent))
	confirmer := f.User(t, "Original confirmer", fmt.Sprintf("private-confirmer-%d@test.invalid", time.Now().UnixNano()))
	f.Member(t, f.ws, confirmer, "member")
	admin := f.User(t, "Admin reader", fmt.Sprintf("private-admin-%d@test.invalid", time.Now().UnixNano()))
	f.Member(t, f.ws, admin, "admin")
	f.Exec(t, "UPDATE seeyon_workflow_document SET issue_id=NULL,chat_session_id=$2 WHERE id=$1", str(f.document), chat)
	f.Exec(t, "UPDATE seeyon_workflow_execution SET confirmed_by=$2 WHERE document_id=$1", str(f.document), confirmer)
	d, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{confirmer, admin} {
		f.request(t, "GET", "/references/"+str(f.document), nil, 200, "X-User-ID", user)
		f.request(t, "PATCH", "/references/"+str(f.document), map[string]any{"version": d.Version, "name": "Forbidden private edit"}, 404, "X-User-ID", user)
	}
	f.request(t, "PATCH", "/references/"+str(f.document), map[string]any{"version": d.Version, "name": "Owner private edit"}, 200)
}

func TestDisabledClaimDoesNotAdoptLegacyReferenceButKeepsFixedSnapshot(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parent := f.Issue(t, "Legacy parent")
	d := f.request(t, "POST", "/references", map[string]any{"name": "Legacy context", "graph": f.graph(), "issue_id": parent}, 201)
	id := d["id"].(string)
	f.Exec(t, "UPDATE seeyon_workflow_document SET orchestration_required=false WHERE id=$1", id)
	f.request(t, "POST", "/references/"+id+"/apply", map[string]any{"version": version(d)}, 200)
	runtime := f.Runtime(t, "Legacy runtime")
	agent := f.Agent(t, "Legacy agent", runtime)
	old := f.Task(t, agent, testutil.Cols{"issue_id": parent, "runtime_id": runtime, "status": "completed"})
	row, err := f.q.GetAgentTask(ctx, uid(old))
	if err != nil {
		t.Fatal(err)
	}
	text, err := TaskContext(ctx, f.q, row)
	if err != nil || text == "" {
		t.Fatalf("fixed context not captured: %v", err)
	}
	snapshot, err := f.q.SeeyonGetWorkflowTaskSnapshot(ctx, uid(old))
	if err != nil {
		t.Fatal(err)
	}
	f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
	fresh := f.Task(t, agent, testutil.Cols{"issue_id": parent, "runtime_id": runtime, "status": "completed"})
	freshRow, err := f.q.GetAgentTask(ctx, uid(fresh))
	if err != nil {
		t.Fatal(err)
	}
	if text, err := TaskContext(ctx, f.q, freshRow); err != nil || text != "" {
		t.Fatalf("disabled new claim injected legacy context: %v / %q", err, text)
	}
	if text, err := TaskContext(ctx, f.q, row); err != nil || text == "" {
		t.Fatalf("fixed snapshot disappeared: %v", err)
	}
	after, err := f.q.SeeyonGetWorkflowTaskSnapshot(ctx, uid(old))
	if err != nil {
		t.Fatal(err)
	}
	if after.DocumentID != snapshot.DocumentID || after.Revision != snapshot.Revision || after.Text != snapshot.Text {
		t.Fatal("disabled claim mutated its fixed snapshot")
	}
}

type deletionQueryProbe struct {
	db.DBTX
	calls int
}

func (p *deletionQueryProbe) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	p.calls++
	return p.DBTX.QueryRow(ctx, query, args...)
}
func (p *deletionQueryProbe) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	p.calls++
	return p.DBTX.Query(ctx, query, args...)
}
func (p *deletionQueryProbe) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	p.calls++
	return p.DBTX.Exec(ctx, query, args...)
}

func TestOrdinaryIssueDeletionStopsAfterSingleRelevanceQuery(t *testing.T) {
	for _, withUnrelatedReference := range []bool{false, true} {
		t.Run(fmt.Sprint(withUnrelatedReference), func(t *testing.T) {
			f := setupAPI(t)
			ctx := context.Background()
			ordinary := f.Issue(t, "Ordinary Issue")
			if withUnrelatedReference {
				f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
				f.request(t, "POST", "/references", map[string]any{"name": "Unrelated reference", "graph": f.graph()}, 201)
				f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
			}
			issue, err := f.q.GetIssue(ctx, uid(ordinary))
			if err != nil {
				t.Fatal(err)
			}
			probe := &deletionQueryProbe{DBTX: f.Pool}
			q := db.New(probe)
			if err := GuardIssueDelete(ctx, q, issue); err != nil {
				t.Fatal(err)
			}
			if probe.calls != 1 {
				t.Fatalf("ordinary preflight queries=%d want 1", probe.calls)
			}
			probe.calls = 0
			scoped, err := LockIssueDeletionWorkflows(ctx, q, []db.Issue{issue})
			if err != nil {
				t.Fatal(err)
			}
			if err := IssueDeleted(scoped, q, issue); err != nil {
				t.Fatal(err)
			}
			if probe.calls != 1 {
				t.Fatalf("ordinary delete transaction feature queries=%d want 1", probe.calls)
			}
		})
	}
}

func TestDeletionFastPathStillCleansEmptyTaskSnapshots(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	ordinary := f.Issue(t, "Snapshot-only Issue")
	runtime := f.Runtime(t, "Snapshot runtime")
	agent := f.Agent(t, "Snapshot agent", runtime)
	task := f.Task(t, agent, testutil.Cols{"issue_id": ordinary, "runtime_id": runtime, "status": "completed"})
	if _, err := f.q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{WorkspaceID: uid(f.ws), TaskID: uid(task)}); err != nil {
		t.Fatal(err)
	}
	issue, err := f.q.GetIssue(ctx, uid(ordinary))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := f.q.WithTx(tx)
	if _, err := q.LockIssueForDelete(ctx, db.LockIssueForDeleteParams{WorkspaceID: uid(f.ws), ID: issue.ID}); err != nil {
		t.Fatal(err)
	}
	scoped, err := LockIssueDeletionWorkflows(ctx, q, []db.Issue{issue})
	if err != nil {
		t.Fatal(err)
	}
	if err := IssueDeleted(scoped, q, issue); err != nil {
		t.Fatal(err)
	}
	if _, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, uid(task)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("snapshot was not cleaned: %v", err)
	}
}

func TestSelectedUnavailableAssigneeHasDistinctFieldErrorCode(t *testing.T) {
	f := setupAPI(t)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	reader := f.User(t, "Planner", fmt.Sprintf("planner-%d@test.invalid", time.Now().UnixNano()))
	f.Member(t, f.ws, reader, "member")
	private := f.Agent(t, "Private selected agent", "")
	parent := f.Issue(t, "Shared planning parent", testutil.Cols{"project_id": f.project})
	graph := f.graph()
	doc := f.request(t, "POST", "/references", map[string]any{"name": "Permission changed after selection", "graph": graph, "issue_id": parent}, 201)
	graph.Nodes[0].Assignee = &Assignee{Type: "agent", ID: private}
	path := "/references/" + doc["id"].(string)
	doc = f.request(t, "PATCH", path, map[string]any{"version": version(doc), "graph": graph}, 200, "X-User-ID", reader)
	refused := f.request(t, "POST", path+"/apply", map[string]any{"version": version(doc)}, 422, "X-User-ID", reader)
	found := false
	for _, raw := range refused["problems"].([]any) {
		problem := raw.(map[string]any)
		if problem["field"] == "assignee" {
			found = true
			if problem["code"] != "assignee_unavailable" {
				t.Fatalf("selected inaccessible agent was treated as missing: %v", problem)
			}
		}
	}
	if !found {
		t.Fatal("missing assignee permission error")
	}
}

func TestGraphValidationProblemsCarryStableCodes(t *testing.T) {
	graph := validGraph()
	graph.Nodes[0].Assignee = nil
	graph.Nodes[0].Title = ""
	graph.Edges = append(graph.Edges, Edge{ID: "cycle", Source: "test", Target: "design", Kind: "dependency"})
	got := map[string]bool{}
	for _, problem := range Validate(graph, true) {
		if problem.Code == "" {
			t.Fatalf("uncoded validation problem: %+v", problem)
		}
		got[problem.Code] = true
	}
	for _, code := range []string{"assignee_required", "title_required", "dependency_cycle"} {
		if !got[code] {
			t.Fatalf("missing stable code %s: %v", code, got)
		}
	}
}

func TestDisabledCaptureOnlyReusesBoundContextOrTrustedParentGeneration(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtime := f.Runtime(t, "Bound context runtime")
	agent := f.Agent(t, "Bound context coordinator", runtime)
	chat := f.ChatSession(t, agent)
	otherChat := f.ChatSession(t, agent)
	graph := f.graph()
	doc := f.request(t, "POST", "/references", map[string]any{"name": "Confirmed private context", "graph": graph, "chat_session_id": chat}, 201)
	id := uid(doc["id"].(string))
	doc = f.request(t, "POST", "/references/"+str(id)+"/apply", map[string]any{"version": version(doc)}, 200)
	raw, _ := json.Marshal(graph)
	execution, err := f.q.SeeyonCreateWorkflowExecution(ctx, db.SeeyonCreateWorkflowExecutionParams{WorkspaceID: uid(f.ws), DocumentID: id, State: ExecutionActive, PlanHash: SemanticPlanHash(uid(f.project), graph), Graph: raw, ConfirmedBy: uid(f.user)})
	if err != nil {
		t.Fatal(err)
	}
	// Pending edits must stay pending while an already-bound chat continues.
	draft := graph
	draft.Nodes = append([]Node(nil), graph.Nodes...)
	draft.Nodes[0].Title = "Unapplied private draft"
	f.request(t, "PATCH", "/references/"+str(id), map[string]any{"version": version(doc), "graph": draft}, 200)
	source := f.Task(t, agent, testutil.Cols{"chat_session_id": chat, "runtime_id": runtime, "status": "completed"})
	parent := f.Issue(t, "Trusted continuation parent", testutil.Cols{"project_id": f.project})
	f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
	selected := WithSelection(ctx, str(id), int32(doc["active_revision"].(float64)), f.user)
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, Capture(selected, f.q.WithTx(tx), uid(f.ws), uid(f.user), uid(otherChat), pgtype.UUID{}, pgtype.UUID{}), "workflow_disabled")
	tx.Rollback(ctx)
	tx, err = f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := Capture(selected, f.q.WithTx(tx), uid(f.ws), uid(f.user), uid(chat), pgtype.UUID{}, uid(source)); err != nil {
		tx.Rollback(ctx)
		t.Fatalf("existing chat could not continue: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err := f.q.SeeyonGetWorkflowTaskSnapshot(ctx, uid(source))
	if err != nil {
		t.Fatal(err)
	}
	if snap.DocumentID != id || strings.Contains(snap.Text, "Unapplied private draft") {
		t.Fatal("continued chat adopted unpublished draft")
	}
	tx, err = f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	guardCode(t, Capture(selected, f.q.WithTx(tx), uid(f.ws), uid(f.user), pgtype.UUID{}, uid(parent), pgtype.UUID{}), "workflow_disabled")
	tx.Rollback(ctx)
	for _, generation := range []int64{execution.Generation + 1, execution.Generation} {
		trusted := WithManagedOperation(selected, WorkflowOperation{DocumentID: id, Kind: OperationCreateParent, Generation: generation})
		tx, err = f.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = Capture(trusted, f.q.WithTx(tx), uid(f.ws), uid(f.user), pgtype.UUID{}, uid(parent), pgtype.UUID{})
		if generation != execution.Generation {
			guardCode(t, err, "workflow_stale_dispatch")
			tx.Rollback(ctx)
			continue
		}
		if err != nil {
			tx.Rollback(ctx)
			t.Fatalf("trusted current generation could not continue: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if saved.IssueID != uid(parent) || saved.ChatSessionID != uid(chat) {
		t.Fatal("trusted parent changed unrelated bindings")
	}
	current, err := DecodeGraph(saved.Graph)
	if err != nil {
		t.Fatal(err)
	}
	if current.Nodes[0].Title != draft.Nodes[0].Title {
		t.Fatal("continuation overwrote private draft")
	}
}

func TestDisabledExecutionDoesNotOfferConfirmationForPendingPlan(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	doc, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: f.document})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := DecodeGraph(doc.Graph)
	if err != nil {
		t.Fatal(err)
	}
	graph.Nodes[0].Title = "Pending changed plan"
	updated := f.request(t, "PATCH", "/references/"+str(f.document), map[string]any{"version": doc.Version, "graph": graph}, 200)
	f.request(t, "POST", "/references/"+str(f.document)+"/apply", map[string]any{"version": version(updated)}, 200)
	f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, nil)
	status := f.request(t, "GET", "/references/"+str(f.document)+"/execution", nil, 200)
	for _, action := range status["allowed_actions"].([]any) {
		if action == "confirm" {
			t.Fatal("disabled workflow offered new plan confirmation")
		}
	}
}

func TestDisabledLegacyBindingReplaysDoNotRewriteExistingLinks(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	parent := f.Issue(t, "Already-bound legacy parent", testutil.Cols{"project_id": f.project})
	child := f.Issue(t, "Already-bound legacy child", testutil.Cols{"parent_issue_id": parent, "project_id": f.project, "assignee_type": "member", "assignee_id": f.user})
	graph := f.graph()
	graph.Nodes[0].IssueID = child
	doc := f.request(t, "POST", "/references", map[string]any{"name": "Existing automatic links", "graph": graph, "issue_id": parent}, 201)
	id := uid(doc["id"].(string))
	f.Exec(t, "UPDATE seeyon_workflow_document SET orchestration_required=false WHERE id=$1", str(id))
	doc = f.request(t, "POST", "/references/"+str(id)+"/apply", map[string]any{"version": version(doc)}, 200)
	runtime := f.Runtime(t, "Replay runtime")
	agent := f.Agent(t, "Replay coordinator", runtime)
	source := f.Task(t, agent, testutil.Cols{"issue_id": parent, "runtime_id": runtime, "status": "completed", "originator_user_id": f.user, "accountable_user_id": f.user})
	if _, err := f.q.SeeyonCreateWorkflowTaskSnapshot(ctx, db.SeeyonCreateWorkflowTaskSnapshotParams{WorkspaceID: uid(f.ws), DocumentID: id, TaskID: uid(source), Revision: int32(doc["active_revision"].(float64)), Text: "Fixed prior reference"}); err != nil {
		t.Fatal(err)
	}
	f.request(t, "PATCH", "/config", map[string]any{"enabled": false}, 200)
	before, err := f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: id})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := f.q.WithTx(tx)
	if err := BindCreatedParentFromTask(ctx, q, uid(f.ws), uid(parent), uid(source), uid(f.user)); err != nil {
		t.Fatalf("parent replay was blocked: %v", err)
	}
	if err := BindCreatedChild(ctx, q, uid(f.ws), uid(parent), uid(child), "member", pgtype.Text{String: "member", Valid: true}, uid(f.user), "design", uid(f.user), pgtype.UUID{}); err != nil {
		t.Fatalf("child replay was blocked: %v", err)
	}
	after, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: uid(f.ws), ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if before.Version != after.Version || before.ActiveRevision != after.ActiveRevision || string(before.Graph) != string(after.Graph) {
		t.Fatal("no-op replay rewrote legacy document")
	}
}
