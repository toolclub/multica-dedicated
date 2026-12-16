package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSeeyonManagedWorkflowUsesNativeIssueHandlers(t *testing.T) {
	for _, off := range []bool{false, true} {
		name := "enabled"
		if off {
			name = "disabled_after_confirmation"
		}
		t.Run(name, func(t *testing.T) { runManagedNativeIssueFlow(t, off, "") })
	}
}

func TestWorkflowAndProjectHandoffsUseSeparateDispatch(t *testing.T) {
	runManagedNativeIssueFlow(t, false, "project-handoff")
}

func TestWorkflowKeepsManagedStatusesWhenDefaultOmitsColumns(t *testing.T) {
	runManagedNativeIssueFlow(t, false, "stored-default")
}

func TestWorkflowWaitsForManualBlockerWithoutSpendingStartAttempts(t *testing.T) {
	runManagedNativeIssueFlow(t, false, "manual-blocker")
}

func TestWorkflowRecoversAnExhaustedBlockerStartOnce(t *testing.T) {
	runManagedNativeIssueFlow(t, false, "exhausted-blocker")
}

func TestWorkflowBlockerBeforePromotion(t *testing.T) {
	for _, mode := range []string{"after-claim", "before-write", "old-receipt"} {
		t.Run(mode, func(t *testing.T) { runManagedNativeIssueFlow(t, false, mode) })
	}
}

func TestWorkflowStatusMenuCompletesAndReopensWithBlockedPredecessor(t *testing.T) {
	runManagedNativeIssueFlow(t, false, "manual")
}

func TestWorkflowBoardStatusPreservesCurrentRoundAndDependencies(t *testing.T) {
	runManagedNativeIssueFlow(t, false, "guided")
}

func TestWorkflowBoardAdvanceChecksTheObservedReviewDelivery(t *testing.T) {
	runManagedNativeIssueFlow(t, false, "stale-advance")
}

func TestMemberDelegatesMiddleNodeInsertionToMika(t *testing.T) {
	runManagedNativeIssueFlow(t, false, "insert-node")
}

func runManagedNativeIssueFlow(t *testing.T, off bool, mode string) {
	ctx := context.Background()
	wasEnabled, err := testHandler.Queries.SeeyonWorkflowEnabled(ctx, parseUUID(testWorkspaceID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dbfx.Exec(t, "UPDATE seeyon_workflow_config SET enabled=$2 WHERE workspace_id=$1", testWorkspaceID, wasEnabled)
	})
	agent, chat, runtime, _ := setupDirectChatSession(t, ctx, "Managed workflow")
	project := dbfx.Project(t, "Managed workflow project")
	if mode == "project-handoff" {
		seedTestCatalog(t)
		setColumnHandoff(t, project, "in_progress", handToAgent(agent, "")).Want(http.StatusOK)
	}
	if mode == "stored-default" {
		seedTestCatalog(t)
		id := projectWorkflowID(t, project)
		req := workflowRequest(http.MethodPatch, "/api/issue-workflows/"+id, map[string]any{"steps": statusSteps("todo", "done", "cancelled")})
		testutil.Call(t, testHandler.UpdateIssueWorkflow, withURLParam(req, "id", id)).Want(http.StatusOK)
	}
	g := workflows.Graph{Description: "Implement the confirmed demo feature and verify its delivery", Nodes: []workflows.Node{
		{ID: "requirements", Title: "Confirm requirement", Description: "Confirm the target", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}},
		{ID: "design", Title: "Design", Description: "Design the solution", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}},
		{ID: "tests", Title: "Test design", Description: "Design verification", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}},
	}, Edges: []workflows.Edge{{ID: "rd", Source: "requirements", Target: "design", Kind: "dependency"}, {ID: "rt", Source: "requirements", Target: "tests", Kind: "dependency"}}}
	if mode == "manual" || mode == "guided" || mode == "stale-advance" || mode == "mixed-blockers" {
		for _, id := range []string{"verification", "queued"} {
			g.Nodes = append(g.Nodes, workflows.Node{ID: id, Title: "Verify delivery - " + id, Description: "Verify the checked design", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}})
			g.Edges = append(g.Edges, workflows.Edge{ID: "design-" + id, Source: "design", Target: id, Kind: "dependency"})
		}
	}
	beforePromotion := mode == "after-claim" || mode == "before-write" || mode == "old-receipt"
	if beforePromotion || mode == "manual-blocker" || mode == "exhausted-blocker" {
		g.Nodes[1].Assignee = &workflows.Assignee{Type: "agent", ID: seededReadyAgentID(t)}
	}
	raw, _ := json.Marshal(g)
	ref := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": testWorkspaceID, "kind": "reference", "owner_id": testUserID, "chat_session_id": chat, "name": "Managed API workflow", "graph": raw, "active_revision": 1, "project_id": project, "project_required": true})
	dbfx.InsertNoID(t, "seeyon_workflow_revision", testutil.Cols{"document_id": ref, "revision": 1, "name": "Managed API workflow", "graph": raw, "text": workflows.Render(ref, "Managed API workflow", 1, g), "created_by": testUserID}, "document_id=$1", ref)
	dbfx.Exec(t, "INSERT INTO seeyon_workflow_config(workspace_id,enabled) VALUES ($1,true) ON CONFLICT(workspace_id) DO UPDATE SET enabled=true", testWorkspaceID)
	t.Cleanup(func() {
		for _, table := range []string{"seeyon_workflow_run", "seeyon_workflow_operation", "seeyon_workflow_node", "seeyon_workflow_execution"} {
			dbfx.Exec(t, "DELETE FROM "+table+" WHERE document_id=$1", ref)
		}
		doc, err := testHandler.Queries.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: parseUUID(testWorkspaceID), ID: parseUUID(ref)})
		if err == nil && doc.IssueID.Valid {
			var children []string
			rows, err := testPool.Query(ctx, "SELECT id::text FROM issue WHERE parent_issue_id=$1", doc.IssueID)
			if err == nil {
				for rows.Next() {
					var id string
					if rows.Scan(&id) == nil {
						children = append(children, id)
					}
				}
				rows.Close()
			}
			for _, id := range children {
				cleanupChildDoneIssue(id)
			}
			cleanupChildDoneIssue(uuidToString(doc.IssueID))
		}
	})
	o := &workflows.Orchestrator{Q: testHandler.Queries, TX: testHandler.TxStarter, Executor: testHandler}
	status, err := o.Status(ctx, parseUUID(testWorkspaceID), parseUUID(ref))
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Confirm(ctx, parseUUID(testWorkspaceID), parseUUID(ref), parseUUID(testUserID), status.PlanHash, false)
	if err != nil {
		t.Fatal(err)
	}
	if off {
		dbfx.Exec(t, "UPDATE seeyon_workflow_config SET enabled=false WHERE workspace_id=$1", testWorkspaceID)
	}
	status, err = o.Reconcile(ctx, parseUUID(testWorkspaceID), parseUUID(ref))
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Nodes) != len(g.Nodes) {
		t.Fatalf("nodes=%+v", status)
	}
	byID := map[string]workflows.ExecutionNode{}
	for _, node := range status.Nodes {
		byID[node.NodeID] = node
		if node.IssueID == "" {
			t.Fatalf("unlinked node: %+v", node)
		}
	}
	if byID["requirements"].State != "running" || byID["design"].State == "running" || byID["tests"].State == "running" {
		t.Fatalf("dependency gate failed: %+v", status)
	}
	parent, err := testHandler.Queries.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: parseUUID(testWorkspaceID), ID: parseUUID(ref)})
	if err != nil || !parent.IssueID.Valid {
		t.Fatalf("parent missing: %v", err)
	}
	for _, node := range status.Nodes {
		issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(node.IssueID))
		if err != nil || issue.ParentIssueID != parent.IssueID || uuidToString(issue.ProjectID) != project {
			t.Fatalf("wrong task scope: %+v err=%v", issue, err)
		}
		if !strings.Contains(issue.Description.String, "**输入**") || !strings.Contains(issue.Description.String, "**输出**") ||
			!strings.Contains(issue.Description.String, "**验收**") || strings.Contains(issue.Description.String, g.Description) {
			t.Fatalf("expected a compact managed child description: %s", issue.Description.String)
		}
	}
	if mode == "mixed-blockers" {
		checkMixedBlockers(t, o, parent, byID)
		return
	}
	if mode == "insert-node" {
		checkDelegatedNodeInsertion(t, o, parent, byID, agent)
		return
	}
	if beforePromotion {
		checkWorkflowBlockerBeforePromotion(t, o, ref, byID, mode)
		return
	}
	if mode == "manual-blocker" || mode == "exhausted-blocker" {
		checkWorkflowManualBlocker(t, o, ref, byID, mode == "exhausted-blocker")
		return
	}
	if mode == "stored-default" {
		if status, _, _ := issueStatusAndAssignee(t, byID["design"].IssueID); status != "backlog" {
			t.Fatalf("waiting node started on %q, want backlog", status)
		}
		ordinary := dbfx.Issue(t, "Ordinary task", testutil.Cols{"project_id": project, "status": "todo"})
		resp := updateIssueForTest(t, ordinary, map[string]any{"status": "in_progress"}).Want(http.StatusBadRequest)
		if code := resp.Map()["code"]; code != "status_not_in_workflow" {
			t.Fatalf("ordinary issue lost Default validation: %v", code)
		}
	}
	blocked := withURLParam(newRequest(http.MethodPatch, "/api/issues/"+byID["design"].IssueID, map[string]any{"status": "todo"}), "id", byID["design"].IssueID)
	testutil.Call(t, testHandler.UpdateIssue, blocked).Want(200)
	// The status on a human task is editable while the current round is waiting,
	// but the edit must not start or accept the node before its predecessor.
	for _, target := range []string{"in_progress", "blocked", "in_progress"} {
		id := byID["design"].IssueID
		req := withURLParam(newRequest(http.MethodPatch, "/api/issues/"+id, map[string]any{"status": target}), "id", id)
		var issue struct{ Status string }
		testutil.Call(t, testHandler.UpdateIssue, req).Want(200).JSON(&issue)
		if issue.Status != target {
			t.Fatalf("waiting human task status = %q, want %q", issue.Status, target)
		}
	}
	waiting, err := o.Reconcile(ctx, parseUUID(testWorkspaceID), parseUUID(ref))
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range waiting.Nodes {
		if node.NodeID == "design" && (node.State != workflows.NodeWaiting || node.Round != byID["design"].Round || node.RunID != "") {
			t.Fatalf("status edit bypassed dependencies: %+v", node)
		}
	}
	if mode == "project-handoff" {
		id := byID["design"].IssueID
		if _, kind, owner := issueStatusAndAssignee(t, id); kind != "member" || owner != testUserID || countIssueTasks(t, id) != 0 {
			t.Fatalf("managed node handed off to %s %s", kind, owner)
		}
		ordinary := dbfx.Issue(t, "Ordinary project delivery", testutil.Cols{"project_id": project})
		req := withURLParam(newRequest(http.MethodPatch, "/api/issues/"+ordinary, map[string]any{"status": "in_progress"}), "id", ordinary)
		testutil.Call(t, testHandler.UpdateIssue, req).Want(200)
		if _, kind, owner := issueStatusAndAssignee(t, ordinary); kind != "agent" || owner != agent || countIssueTasks(t, ordinary) != 1 {
			t.Fatalf("ordinary issue expected exactly one handoff to %s, got %s %s", agent, kind, owner)
		}
		return
	}
	if mode == "stale-advance" {
		checkStaleBoardAdvance(t, o, ref, byID)
		return
	}
	if mode == "guided" {
		checkBoardOnlyStatus(t, o, ref, byID)
		return
	}
	if mode == "manual" {
		checkManualCompletion(t, o, ref, byID, agent, runtime)
		return
	}
	complete := withURLParam(newRequest(http.MethodPatch, "/api/issues/"+byID["requirements"].IssueID, map[string]any{"status": "done"}), "id", byID["requirements"].IssueID)
	testutil.Call(t, testHandler.UpdateIssue, complete).Want(200)
	status, err = o.Reconcile(ctx, parseUUID(testWorkspaceID), parseUUID(ref))
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range status.Nodes {
		if node.NodeID == "requirements" {
			continue
		}
		if node.State != "running" {
			t.Fatalf("parallel branch not released: %+v", status)
		}
		issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(node.IssueID))
		if err != nil || !strings.Contains(issue.Description.String, "mention://issue/"+byID["requirements"].IssueID) {
			t.Fatalf("started child is missing its accepted upstream Issue link: %s (%v)", issue.Description.String, err)
		}
	}
	before := dbfx.Count(t, "SELECT count(*) FROM issue WHERE parent_issue_id=$1", parent.IssueID)
	if _, err = o.Reconcile(ctx, parseUUID(testWorkspaceID), parseUUID(ref)); err != nil {
		t.Fatal(err)
	}
	if after := dbfx.Count(t, "SELECT count(*) FROM issue WHERE parent_issue_id=$1", parent.IssueID); after != before {
		t.Fatal("reconcile duplicated children")
	}
	var previousReason string
	for _, reason := range []string{"Include the requested desktop scope", "Add the chosen mobile behavior"} {
		// The subsequent review is for a newly submitted delivery. While the
		// human is still working, edits to the correction stay in the same round.
		if previousReason != "" {
			child := byID["design"].IssueID
			testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest(http.MethodPut, "/api/issues/"+child, map[string]any{"status": "in_review"}), "id", child)).Want(200)
			status, err = o.Reconcile(ctx, parseUUID(testWorkspaceID), parseUUID(ref))
			if err != nil {
				t.Fatal(err)
			}
		}
		var reworked workflows.ExecutionStatus
		reworked, err = o.Rework(ctx, parseUUID(testWorkspaceID), parseUUID(ref), parseUUID(testUserID), status.Version, "design", reason)
		if err != nil {
			t.Fatal(err)
		}
		status, err = o.Reconcile(ctx, parseUUID(testWorkspaceID), parseUUID(ref))
		if err != nil {
			t.Fatal(err)
		}
		for _, node := range status.Nodes {
			issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(node.IssueID))
			if err != nil || node.IssueID != byID[node.NodeID].IssueID {
				t.Fatalf("rework did not preserve %s: %v", node.NodeID, err)
			}
			body := issue.Description.String
			if node.NodeID == "design" {
				if node.State != "running" || node.Round <= 1 || issue.Status != "in_progress" || !strings.Contains(body, "**本轮返工要求**\n\n- "+reason) ||
					strings.Contains(body, g.Description) || (previousReason != "" && strings.Contains(body, previousReason)) {
					t.Fatalf("restarted human task did not show just the current round's correction: %+v %q", node, body)
				}
			} else if strings.Contains(body, reason) {
				t.Fatalf("unrelated task %s received a rework correction", node.NodeID)
			}
		}
		if status.Generation != reworked.Generation {
			t.Fatal("displaying the rework reason started another generation")
		}
		previousReason = reason
	}
}

func checkWorkflowBlockerBeforePromotion(t *testing.T, o *workflows.Orchestrator, ref string, nodes map[string]workflows.ExecutionNode, mode string) {
	t.Helper()
	ctx := t.Context()
	ws, doc := parseUUID(testWorkspaceID), parseUUID(ref)
	design := nodes["design"]
	external := blockerTestIssue(t, map[string]any{"status": "todo"})
	addBlocker := func() {
		updateIssueForTest(t, design.IssueID, map[string]any{"blocked_by": []string{external.ID}}).Want(http.StatusOK)
	}
	o.Executor = workflowRevisionExecutor(func(ctx context.Context, op workflows.WorkflowOperation) (workflows.WorkflowOperationResult, error) {
		if op.Kind != workflows.OperationStart || op.NodeID != "design" {
			return testHandler.ExecuteWorkflowOperation(ctx, op)
		}
		if mode == "after-claim" {
			addBlocker()
			return testHandler.ExecuteWorkflowOperation(ctx, op)
		}
		// The edge commits after the adapter reads the Issue but before its CAS.
		return workflows.ExecuteNativeIssueOperation(ctx, o.Q, op, func(ctx context.Context, op workflows.WorkflowOperation, method, id string, body any, action string) (json.RawMessage, error) {
			if action != "update" {
				t.Fatalf("unexpected action before release: %s", action)
			}
			addBlocker()
			return testHandler.workflowRequest(ctx, op, method, id, body, testHandler.UpdateIssue)
		})
	})
	updateIssueForTest(t, nodes["requirements"].IssueID, map[string]any{"status": "done"}).Want(http.StatusOK)
	if _, err := o.Reconcile(ctx, ws, doc); err != nil {
		t.Fatal(err)
	}
	o.Executor = testHandler
	const starts = " FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id='design' AND kind='start'"
	if mode != "after-claim" {
		updateIssueForTest(t, design.IssueID, map[string]any{"title": "Member title", "description": "Member notes"}).Want(http.StatusOK)
	}
	if mode == "old-receipt" {
		dbfx.Exec(t, "UPDATE seeyon_workflow_operation SET payload=payload-'start_issue',state='abandoned',attempts=10,error='revision_conflict',lease_until=NULL WHERE document_id=$1 AND node_id='design' AND kind='start'", doc)
	}
	if _, err := o.Reconcile(ctx, ws, doc); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := issueStatusAndAssignee(t, design.IssueID); status != "backlog" || countIssueTasks(t, design.IssueID) != 0 {
		t.Fatalf("blocked start promoted the issue to %s", status)
	}
	if dbfx.Count(t, "SELECT count(*)"+starts+" AND ((attempts=1 AND state='pending') OR (attempts=10 AND state='abandoned'))", doc) != 1 {
		t.Fatal("spent another attempt before release")
	}
	if mode == "before-write" {
		updateIssueForTest(t, design.IssueID, map[string]any{"remove_blocked_by": []string{external.ID}}).Want(http.StatusOK)
	} else {
		updateIssueForTest(t, external.ID, map[string]any{"status": "done"}).Want(http.StatusOK)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := o.Reconcile(ctx, ws, doc)
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	n, err := o.Q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "design"})
	if err != nil || n.State != workflows.NodeRunning || n.Round != design.Round || n.DispatchEpoch != design.DispatchEpoch || n.IssueID != parseUUID(design.IssueID) || !n.RunID.Valid || countIssueTasks(t, design.IssueID) != 1 {
		t.Fatalf("expected one run for the same issue and dispatch after release: node=%+v err=%v", n, err)
	}
	issue, err := o.Q.GetIssue(ctx, n.IssueID)
	if err != nil {
		t.Fatal(err)
	}
	if mode == "after-claim" {
		if !strings.Contains(issue.Description.String, "mention://issue/"+nodes["requirements"].IssueID) {
			t.Fatal("the unchanged brief lost its input links")
		}
	} else if issue.Title != "Member title" || issue.Description.String != "Member notes" {
		t.Fatal("the recovered dispatch overwrote a member edit")
	}
	if mode == "old-receipt" && dbfx.Count(t, "SELECT count(*)"+starts+" AND state='superseded' AND attempts=10", doc) != 1 {
		t.Fatal("reused the exhausted operation's lease counter")
	}
}

func checkWorkflowManualBlocker(t *testing.T, o *workflows.Orchestrator, ref string, nodes map[string]workflows.ExecutionNode, exhausted bool) {
	t.Helper()
	ctx := t.Context()
	ws, doc := parseUUID(testWorkspaceID), parseUUID(ref)
	design := nodes["design"].IssueID
	external := blockerTestIssue(t, map[string]any{"status": "todo"})
	reconcile := func() {
		t.Helper()
		if _, err := o.Reconcile(ctx, ws, doc); err != nil {
			t.Fatal(err)
		}
	}
	if exhausted {
		// Let the native start commit its promotion, then add a dependency
		// just before the rerun. This produces the original refusal receipt.
		o.Executor = workflowRevisionExecutor(func(ctx context.Context, op workflows.WorkflowOperation) (workflows.WorkflowOperationResult, error) {
			if op.Kind != workflows.OperationStart || op.NodeID != "design" {
				return testHandler.ExecuteWorkflowOperation(ctx, op)
			}
			return workflows.ExecuteNativeIssueOperation(ctx, o.Q, op, func(ctx context.Context, op workflows.WorkflowOperation, method, id string, body any, action string) (json.RawMessage, error) {
				if action == "rerun" {
					updateIssueForTest(t, design, map[string]any{"blocked_by": []string{external.ID}}).Want(http.StatusOK)
					return testHandler.workflowRequest(ctx, op, method, id, body, testHandler.RerunIssue)
				}
				return testHandler.workflowRequest(ctx, op, method, id, body, testHandler.UpdateIssue)
			})
		})
	} else {
		updateIssueForTest(t, design, map[string]any{"blocked_by": []string{external.ID}}).Want(http.StatusOK)
	}
	updateIssueForTest(t, nodes["requirements"].IssueID, map[string]any{"status": "done"}).Want(http.StatusOK)
	reconcile()
	o.Executor = testHandler
	if status, _, _ := issueStatusAndAssignee(t, nodes["tests"].IssueID); status != "in_progress" {
		t.Fatalf("independent branch did not start: %s", status)
	}
	const starts = " FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id='design' AND kind='start'"
	if exhausted {
		dbfx.Exec(t, "UPDATE seeyon_workflow_operation SET lease_until=NULL WHERE document_id=$1 AND node_id='design' AND kind='start' AND state='failed'", doc)
		reconcile()
		if dbfx.Count(t, "SELECT count(*)"+starts+" AND state='failed' AND attempts=1 AND error=$2", doc, service.ErrIssueHasBlockers.Error()) != 1 {
			t.Fatal("an open blocker spent another retry")
		}
		// Simulate the exhausted receipt left by an earlier worker.
		dbfx.Exec(t, "UPDATE seeyon_workflow_operation SET state='abandoned',attempts=10 WHERE document_id=$1 AND node_id='design' AND kind='start'", doc)
		reconcile()
		if dbfx.Count(t, "SELECT count(*)"+starts+" AND state='abandoned' AND attempts=10", doc) != 1 {
			t.Fatal("retried an exhausted start before its blocker cleared")
		}
	} else {
		for range 11 {
			reconcile()
		}
		if dbfx.Count(t, "SELECT count(*)"+starts+" AND attempts>0", doc) != 0 {
			t.Fatal("waiting for an external blocker spent a start attempt")
		}
		if status, _, _ := issueStatusAndAssignee(t, design); status != "backlog" || countIssueTasks(t, design) != 0 {
			t.Fatalf("blocked node advanced before release: %s", status)
		}
	}
	current, err := o.Status(ctx, ws, doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range current.Nodes {
		if step.NodeID == "design" && (step.State != workflows.NodeWaiting || step.Reason != "workflow_waiting_for_predecessor") {
			t.Fatalf("manually blocked step looked ready: %s %s", step.State, step.Reason)
		}
	}
	updateIssueForTest(t, external.ID, map[string]any{"status": "done"}).Want(http.StatusOK)
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	for range 2 {
		if err := svc.TickWorkspaces(ctx, ws); err != nil {
			t.Fatal(err)
		}
		reconcile()
	}
	n, err := o.Q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: ws, DocumentID: doc, NodeID: "design"})
	if err != nil || n.State != workflows.NodeRunning || !n.RunID.Valid || countIssueTasks(t, design) != 1 {
		t.Fatalf("expected one managed run after release, node=%+v err=%v", n, err)
	}
	if dbfx.Count(t, "SELECT count(*)"+starts+" AND state='completed' AND attempts=1", doc) != 1 {
		t.Fatal("release did not receive a fresh dispatch budget")
	}
	if exhausted && dbfx.Count(t, "SELECT count(*)"+starts+" AND state='superseded' AND attempts=10", doc) != 1 {
		t.Fatal("the exhausted operation's lease counter was reused")
	}
}

func checkStaleBoardAdvance(t *testing.T, o *workflows.Orchestrator, ref string, original map[string]workflows.ExecutionNode) {
	t.Helper()
	ctx := t.Context()
	edit := func(id string, body map[string]any) {
		t.Helper()
		testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest(http.MethodPut, "/api/issues/"+id, body), "id", id)).Want(200)
	}
	observe := func() map[string]workflows.ExecutionNode {
		t.Helper()
		state, err := o.Reconcile(ctx, parseUUID(testWorkspaceID), parseUUID(ref))
		if err != nil {
			t.Fatal(err)
		}
		nodes := make(map[string]workflows.ExecutionNode)
		for _, n := range state.Nodes {
			nodes[n.NodeID] = n
		}
		return nodes
	}
	edit(original["requirements"].IssueID, map[string]any{"status": "done"})
	id := observe()["design"].IssueID
	edit(id, map[string]any{"status": "in_review"})
	design := observe()["design"]
	issue := func() db.Issue {
		t.Helper()
		i, err := testHandler.Queries.GetIssue(ctx, parseUUID(id))
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	before := issue()
	edit(id, map[string]any{"description": "Replaced the reviewed delivery with a different scope"})
	after := issue()
	if design.State != workflows.NodeReview || after.Revision <= before.Revision {
		t.Fatal("expected a replacement during review")
	}
	advance := map[string]any{"status": "done", "workflow_document_id": ref, "workflow_node_id": design.NodeID, "workflow_status_intent": "advance", "workflow_node_round": design.Round, "workflow_dispatch_epoch": design.DispatchEpoch, "workflow_issue_revision": before.Revision}
	batch := newRequest(http.MethodPost, "/api/issues/batch-update", map[string]any{"issue_ids": []string{id}, "updates": map[string]any{"status": "done", "workflow_observations": map[string]any{id: advance}}})
	var result struct {
		Updated int `json:"updated"`
		Errors  []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	testutil.Call(t, testHandler.BatchUpdateIssues, batch).Want(200).JSON(&result)
	if result.Updated != 0 || len(result.Errors) != 1 || result.Errors[0].Code != "workflow_acceptance_stale" {
		t.Errorf("stale batch changed the delivery: %+v", result)
	}
	advance["before_id"], advance["after_id"] = nil, nil
	move := func(want int) {
		t.Helper()
		request := withURLParam(newRequest(http.MethodPost, "/api/issues/"+id+"/move", advance), "id", id)
		testutil.Call(t, testHandler.MoveIssue, request).Want(want)
	}
	move(409)
	if s := observe(); s["design"].State != workflows.NodeReview || s["verification"].State == workflows.NodeRunning || issue().Revision != after.Revision {
		t.Fatal("stale approval changed the node or started downstream work")
	}
	advance["workflow_issue_revision"] = after.Revision
	move(200)
	if s := observe(); s["design"].State != workflows.NodeAccepted || s["verification"].State != workflows.NodeRunning {
		t.Fatal("reviewer could not accept the fresh delivery")
	}
}

func checkBoardOnlyStatus(t *testing.T, o *workflows.Orchestrator, ref string, original map[string]workflows.ExecutionNode) {
	t.Helper()
	ctx := context.Background()
	edit := func(id string, body map[string]any, status int) {
		t.Helper()
		request := withURLParam(newRequest(http.MethodPut, "/api/issues/"+id, body), "id", id)
		testutil.Call(t, testHandler.UpdateIssue, request).Want(status)
	}
	observe := func() map[string]workflows.ExecutionNode {
		t.Helper()
		state, err := o.Reconcile(ctx, parseUUID(testWorkspaceID), parseUUID(ref))
		if err != nil {
			t.Fatal(err)
		}
		nodes := make(map[string]workflows.ExecutionNode)
		for _, n := range state.Nodes {
			nodes[n.NodeID] = n
		}
		return nodes
	}
	design := original["design"]
	hold := map[string]any{"status": "done", "workflow_status_intent": "status_only", "workflow_node_round": design.Round, "workflow_dispatch_epoch": design.DispatchEpoch}
	hold["before_id"], hold["after_id"] = nil, nil
	hold["workflow_document_id"], hold["workflow_node_id"] = ref, design.NodeID
	move := withURLParam(newRequest(http.MethodPost, "/api/issues/"+design.IssueID+"/move", hold), "id", design.IssueID)
	testutil.Call(t, testHandler.MoveIssue, move).Want(200)
	delete(hold, "before_id")
	delete(hold, "after_id")
	edit(design.IssueID, hold, 200)
	edit(design.IssueID, map[string]any{"status": "done", "title": "Address book scope"}, 200)
	edit(original["requirements"].IssueID, map[string]any{"status": "done"}, 200)
	nodes := observe()
	if got := nodes["design"]; got.StatusDisposition != "deferred" || got.State == workflows.NodeAccepted || got.Round != design.Round ||
		nodes["verification"].State == workflows.NodeRunning || nodes["tests"].State != workflows.NodeRunning {
		t.Fatalf("deferred node or independent branch advanced incorrectly: %+v", nodes)
	}
	edit(design.IssueID, map[string]any{"status": "done", "workflow_status_intent": "advance", "workflow_node_round": design.Round, "workflow_dispatch_epoch": design.DispatchEpoch}, 409)
	fresh := nodes["design"]
	advance := map[string]any{"status": "done", "workflow_status_intent": "advance", "workflow_node_round": fresh.Round, "workflow_dispatch_epoch": fresh.DispatchEpoch}
	evidenceFile := func(issueID string) string {
		return dbfx.Insert(t, "attachment", testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": issueID, "uploader_type": "member", "uploader_id": testUserID, "filename": "scope.md", "url": "https://example.test/not-in-receipt", "content_type": "text/markdown", "size_bytes": 10})
	}
	evidence := map[string]any{"note": "Reviewed address book scope", "attachments": []map[string]string{{"id": evidenceFile(original["tests"].IssueID)}}}
	advance["acceptance_evidence"] = evidence
	edit(design.IssueID, advance, 409)
	file := evidenceFile(design.IssueID)
	evidence["attachments"] = []map[string]string{{"id": file, "label": "wrong-client-label"}}
	oldDelivery, err := testHandler.Queries.GetIssue(ctx, parseUUID(design.IssueID))
	if err != nil {
		t.Fatal(err)
	}
	advance["workflow_issue_revision"] = oldDelivery.Revision
	dbfx.Exec(t, "UPDATE issue SET description='Replacement delivery',revision=revision+1 WHERE id=$1", design.IssueID)
	edit(design.IssueID, advance, 409)
	ordinaryBefore := dbfx.Issue(t, "Ordinary batch member", testutil.Cols{})
	staleBatch := newRequest(http.MethodPost, "/api/issues/batch-update", map[string]any{"issue_ids": []string{design.IssueID, ordinaryBefore}, "updates": map[string]any{"status": "done", "workflow_observations": map[string]any{design.IssueID: advance}}})
	var partial struct {
		Updated int `json:"updated"`
		Errors  []struct {
			ID   string `json:"issue_id"`
			Code string `json:"code"`
		} `json:"errors"`
	}
	testutil.Call(t, testHandler.BatchUpdateIssues, staleBatch).Want(200).JSON(&partial)
	if partial.Updated != 1 || len(partial.Errors) != 1 || partial.Errors[0].ID != design.IssueID || partial.Errors[0].Code != "workflow_acceptance_stale" {
		t.Fatalf("incorrect batch delivery result: %+v", partial)
	}
	if n := observe()["design"]; n.State == workflows.NodeAccepted {
		t.Fatal("stale delivery was accepted")
	}
	freshDelivery, err := testHandler.Queries.GetIssue(ctx, parseUUID(design.IssueID))
	if err != nil {
		t.Fatal(err)
	}
	advance["workflow_issue_revision"] = freshDelivery.Revision

	edit(design.IssueID, advance, 200)
	edit(design.IssueID, advance, 200)
	// Undo snapshots may predate the workflow binding. Neither a single
	// inverse status patch nor a mixed batch should undo acceptance.
	edit(design.IssueID, map[string]any{"status": "in_progress", "workflow_status_intent": "status_only"}, 200)
	if got := observe()["design"]; got.State != workflows.NodeAccepted || got.StatusDisposition != "accepted_preserved" || got.Round != design.Round {
		t.Fatalf("single status undo reopened the accepted round: %+v", got)
	}
	edit(design.IssueID, map[string]any{"status": "done", "workflow_status_intent": "status_only"}, 200)
	ordinaryBatch := dbfx.Issue(t, "Ordinary undo target", testutil.Cols{"status": "backlog", "assignee_type": "agent", "assignee_id": seededReadyAgentID(t)})
	batch := newRequest(http.MethodPost, "/api/issues/batch-update", map[string]any{"issue_ids": []string{design.IssueID, ordinaryBatch}, "updates": map[string]any{"status": "in_progress", "workflow_status_intent": "status_only"}})
	testutil.Call(t, testHandler.BatchUpdateIssues, batch).Want(200)
	if status, _, _ := issueStatusAndAssignee(t, ordinaryBatch); status != "in_progress" || countIssueTasks(t, ordinaryBatch) != 1 {
		t.Fatalf("mixed batch suppressed ordinary promotion: %s", status)
	}
	edit(design.IssueID, map[string]any{"status": "in_progress"}, 200)
	nodes = observe()
	if got := nodes["design"]; got.State != workflows.NodeAccepted || got.StatusDisposition != "accepted_preserved" || got.Round != design.Round ||
		nodes["verification"].State != workflows.NodeRunning {
		t.Fatalf("board edit lost acceptance or blocked legitimate downstream work: %+v", nodes)
	}
	saved := nodes["design"].AcceptanceEvidence
	if saved == nil || saved.Note != "Reviewed address book scope" || len(saved.Attachments) != 1 || saved.Attachments[0].ID != file || saved.Attachments[0].Label != "scope.md" {
		t.Fatalf("stored acceptance lost verified evidence: %+v", saved)
	}
	if count := dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_operation WHERE document_id=$1 AND node_id='verification' AND kind='start' AND state='completed'", ref); count != 1 {
		t.Fatalf("downstream start receipts = %d, want 1", count)
	}
	edit(design.IssueID, map[string]any{"status": "in_progress", "workflow_status_intent": "advance"}, 200)
	nodes = observe()
	if got := nodes["design"]; got.Round != design.Round+1 || got.StatusDisposition != "" || got.AcceptanceEvidence != nil || got.State == workflows.NodeAccepted {
		t.Fatalf("explicit reopen from preserved board status didn't reopen: %+v", got)
	}
	// A stale card for a released node cannot turn an ordinary status write
	// into a promise to defer this manually controlled Issue.
	released := nodes["tests"]
	dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='released' WHERE document_id=$1 AND node_id='tests'", ref)
	edit(released.IssueID, map[string]any{"status": "done", "workflow_status_intent": "status_only", "workflow_node_round": released.Round, "workflow_dispatch_epoch": released.DispatchEpoch}, 409)
	edit(released.IssueID, map[string]any{"status": "done", "workflow_status_intent": "status_only"}, 200)
	got := observe()["tests"]
	if got.State != workflows.NodeReleased || got.StatusDisposition != "" || !got.DependencyAccepted {
		t.Fatalf("native completion of a released node = %+v", got)
	}
	ordinary := dbfx.Issue(t, "An unbound Issue", nil)
	edit(ordinary, map[string]any{"status": "done", "workflow_status_intent": "status_only"}, 200)
	if count := dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_node WHERE issue_id=$1", ordinary); count != 0 {
		t.Fatal("ordinary Issue acquired an orchestration binding")
	}
}

func checkManualCompletion(t *testing.T, o *workflows.Orchestrator, ref string, before map[string]workflows.ExecutionNode, agent, runtime string) {
	t.Helper()
	setStatus := func(node, state string) {
		id := before[node].IssueID
		req := withURLParam(newRequest(http.MethodPatch, "/api/issues/"+id, map[string]any{"status": state}), "id", id)
		var updated struct{ Status string }
		testutil.Call(t, testHandler.UpdateIssue, req).Want(200).JSON(&updated)
		if updated.Status != state {
			t.Fatalf("%s status = %q, want %q", node, updated.Status, state)
		}
	}
	reconcile := func() map[string]workflows.ExecutionNode {
		t.Helper()
		s, err := o.Reconcile(context.Background(), parseUUID(testWorkspaceID), parseUUID(ref))
		if err != nil {
			t.Fatal(err)
		}
		nodes := make(map[string]workflows.ExecutionNode, len(s.Nodes))
		for _, n := range s.Nodes {
			nodes[n.NodeID] = n
		}
		return nodes
	}
	setStatus("requirements", "blocked")
	setStatus("design", "done")
	setStatus("design", "done")
	completed := reconcile()
	if completed["design"].State != workflows.NodeAccepted || completed["verification"].State != workflows.NodeRunning || completed["tests"].State != workflows.NodeWaiting {
		t.Fatalf("only the branch with a completed predecessor should start: %+v", completed)
	}
	upstream, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(before["requirements"].IssueID))
	if err != nil || upstream.Status != "blocked" {
		t.Fatalf("manual completion also changed the upstream Issue: %+v %v", upstream, err)
	}
	firstRound := completed["design"].Round
	queued := dbfx.Task(t, agent, testutil.Cols{"issue_id": completed["queued"].IssueID, "runtime_id": runtime, "status": "queued"})
	if err := testHandler.Queries.SeeyonBindWorkflowRun(context.Background(), db.SeeyonBindWorkflowRunParams{
		TaskID: parseUUID(queued), WorkspaceID: parseUUID(testWorkspaceID), DocumentID: parseUUID(ref),
		NodeID: "queued", Round: completed["queued"].Round, DispatchEpoch: completed["queued"].DispatchEpoch,
	}); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE seeyon_workflow_node SET run_id=$2 WHERE document_id=$1 AND node_id='queued'", ref, queued)
	setStatus("design", "blocked")
	setStatus("design", "in_progress")
	reopened := reconcile()
	if reopened["design"].Round != firstRound+1 || reopened["design"].State != workflows.NodeWaiting ||
		reopened["verification"].Round != completed["verification"].Round || reopened["verification"].State != workflows.NodeRunning {
		t.Fatalf("reopen should advance only this node and keep already-started work: %+v", reopened)
	}
	task, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(queued))
	if err != nil || task.Status != "cancelled" || reopened["queued"].State != workflows.NodeWaiting || reopened["queued"].RunID != "" {
		t.Fatalf("queued verification retained superseded work: node=%+v status=%s err=%v", reopened["queued"], task.Status, err)
	}
}

func TestSeeyonWorkflowConversationConfirmationIsAtomic(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		revision   int
		status     int
		confirmed  bool
	}{
		{"explicit", "可以，按这个来。", 1, 201, true},
		{"mika suggested confirmation", "确认执行", 1, 201, false},
		{"natural standalone confirmation", "方案没问题，就按这个工作流开始安排吧。", 1, 201, false},
		{"qualified confirmation", "确认执行，但先换负责人", 1, 201, false},
		{"change", "可以，不过先换一个负责人", 1, 201, false},
		{"stale attachment", "可以，按这个来。", 999, 409, false},
		{"proposal not ready", "按此方案安排", 1, 201, false},
		{"ordinary acknowledgement", "好的", 1, 201, false},
		{"ready acknowledgement", "好的", 1, 201, false},
		{"ordinary consent header", "好的", 1, 201, false},
		{"ready acknowledgement english", "yes", 1, 201, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			agent, chat, runtime, _ := setupDirectChatSession(t, ctx, "Conversation confirmation")
			project := dbfx.Project(t, "Confirmation project")
			g := workflows.Graph{Nodes: []workflows.Node{{ID: "review", Title: "Review", Description: "Review goal", Assignee: &workflows.Assignee{Type: "member", ID: testUserID}}}, Edges: []workflows.Edge{}}
			raw, _ := json.Marshal(g)
			ref := dbfx.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": testWorkspaceID, "kind": "reference", "owner_id": testUserID, "chat_session_id": chat, "name": "Confirm plan", "graph": raw, "active_revision": 1, "project_id": project, "project_required": true})
			dbfx.InsertNoID(t, "seeyon_workflow_revision", testutil.Cols{"document_id": ref, "revision": 1, "name": "Confirm plan", "graph": raw, "text": workflows.Render(ref, "Confirm plan", 1, g), "created_by": testUserID}, "document_id=$1", ref)
			proposalTask := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "chat_session_id": chat, "status": "completed", "originator_user_id": testUserID, "accountable_user_id": testUserID, "initiator_user_id": testUserID})
			dbfx.InsertNoID(t, "seeyon_workflow_task_snapshot", testutil.Cols{"task_id": proposalTask, "workspace_id": testWorkspaceID, "document_id": ref, "revision": 1, "text": "Plan", "proposal_revision": 1, "proposal_plan_hash": workflows.SemanticPlanHash(parseUUID(project), g)}, "task_id=$1", proposalTask)
			if tc.name == "proposal not ready" || tc.name == "ordinary acknowledgement" {
				dbfx.Exec(t, "UPDATE seeyon_workflow_task_snapshot SET proposal_plan_hash='different-plan' WHERE task_id=$1", proposalTask)
			}
			dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "task_id": proposalTask, "role": "assistant", "content": "Proposed review\n```mermaid\nflowchart LR\nA[Review]\n```"})
			dbfx.Exec(t, "INSERT INTO seeyon_workflow_config(workspace_id,enabled) VALUES($1,true) ON CONFLICT(workspace_id) DO UPDATE SET enabled=true", testWorkspaceID)
			t.Cleanup(func() {
				for _, table := range []string{"seeyon_workflow_run", "seeyon_workflow_operation", "seeyon_workflow_node", "seeyon_workflow_execution", "seeyon_workflow_task_snapshot"} {
					dbfx.Exec(t, "DELETE FROM "+table+" WHERE document_id=$1", ref)
				}
			})
			body := map[string]any{"content": tc.text, "workflow_reference_id": ref, "workflow_revision": tc.revision}

			if tc.name == "explicit" {
				body["workflow_confirm_plan_hash"] = workflows.SemanticPlanHash(parseUUID(project), g)
			}
			req := withURLParam(newRequest(http.MethodPost, "/api/chat-sessions/"+chat+"/messages", body), "sessionId", chat)
			if tc.name == "ordinary consent header" || tc.name == "explicit" {
				req.Header.Set("X-Confirm-Credential-Sharing", "1")
			}
			testutil.Call(t, testHandler.SendChatMessage, withChatTestWorkspaceCtx(t, req)).Want(tc.status)
			if tc.name == "ordinary consent header" && dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_task_snapshot WHERE document_id=$1 AND conversation_user_id IS NOT NULL AND NOT conversation_credential_consent", ref) != 1 {
				t.Fatal("ordinary coordinator consent became workflow consent")
			}
			if tc.name == "explicit" && dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1 AND credential_sharing_confirmed", ref) != 1 {
				t.Fatal("structured workflow consent not retained")
			}
			count := dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1", ref)
			if (count == 1) != tc.confirmed {
				t.Fatalf("confirmation=%d expected=%v", count, tc.confirmed)
			}
			if tc.status != 201 && dbfx.Count(t, "SELECT count(*) FROM chat_message WHERE chat_session_id=$1 AND role='user'", chat) != 0 {
				t.Fatal("failed confirmation left a user message")
			}
			if tc.name == "natural standalone confirmation" {
				var currentTaskID string
				if err := testPool.QueryRow(ctx, "SELECT task_id::text FROM chat_message WHERE chat_session_id=$1 AND role='user' ORDER BY created_at DESC LIMIT 1", chat).Scan(&currentTaskID); err != nil {
					t.Fatal(err)
				}
				dbfx.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", currentTaskID)
				o := &workflows.Orchestrator{Q: testHandler.Queries, TX: testHandler.TxStarter}
				confirmed, err := o.ConfirmMessage(ctx, parseUUID(testWorkspaceID), parseUUID(ref), parseUUID(currentTaskID), "", workflows.SemanticPlanHash(parseUUID(project), g), testHandler.CheckWorkflowConversationConfirmation)
				if err != nil || confirmed.State != "active" {
					t.Fatalf("semantic confirmation failed: %+v %v", confirmed, err)
				}
			}
			if tc.name == "explicit" {
				dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET state='paused' WHERE document_id=$1", ref)
				repeated := withURLParam(newRequest(http.MethodPost, "/api/chat-sessions/"+chat+"/messages", map[string]any{"content": "按此方案安排", "workflow_reference_id": ref, "workflow_revision": 1}), "sessionId", chat)
				testutil.Call(t, testHandler.SendChatMessage, withChatTestWorkspaceCtx(t, repeated)).Want(201)
				if dbfx.Count(t, "SELECT count(*) FROM seeyon_workflow_execution WHERE document_id=$1 AND state='paused'", ref) != 1 {
					t.Fatal("repeated confirmation resumed or duplicated the execution")
				}
			}
		})
	}
}

func checkDelegatedNodeInsertion(t *testing.T, o *workflows.Orchestrator, doc db.SeeyonWorkflowDocument, original map[string]workflows.ExecutionNode, agent string) {
	t.Helper()
	ctx := context.Background()
	parent := uuidToString(doc.IssueID)
	member := dbfx.User(t, "Workflow participant", parent+"@test.invalid")
	dbfx.Member(t, testWorkspaceID, member, "member")
	dbfx.Exec(t, "UPDATE agent SET system_key='mika', visibility='workspace', permission_mode='public_to' WHERE id=$1", agent)
	dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": agent, "target_type": "workspace", "target_id": testWorkspaceID, "created_by": testUserID}, "agent_id=$1", agent)
	content := "[@Mika](mention://agent/" + agent + ") Insert a scope review between requirements and design"
	comment := withWorkspaceMemberContextFor(t, newRequest(http.MethodPost, "/api/issues/"+parent+"/comments", map[string]any{"content": content}), testWorkspaceID, member)
	var posted struct{ ID string }
	testutil.Call(t, testHandler.CreateComment, withURLParam(comment, "id", parent)).Want(201).JSON(&posted)
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM comment WHERE id=$1", posted.ID) })
	var task string
	if err := testPool.QueryRow(ctx, "SELECT id::text FROM agent_task_queue WHERE trigger_comment_id=$1 AND agent_id=$2 AND originator_user_id=$3", posted.ID, agent, member).Scan(&task); err != nil {
		t.Fatalf("member mention did not dispatch Mika: %v", err)
	}
	markTaskRunning(t, ctx, task)
	router := chi.NewRouter()
	workflows.Register(router, testHandler.Queries, testHandler.TxStarter, nil)
	path := "/api/seeyon/workflows/references/" + uuidToString(doc.ID)
	call := func(method, target string, body any) int {
		req := withWorkspaceMemberContextFor(t, newRequest(method, target, body), testWorkspaceID, member)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agent)
		req.Header.Set("X-Task-ID", task)
		var saved struct{ Version int }
		testutil.Call(t, router.ServeHTTP, req).Want(200).JSON(&saved)
		return saved.Version
	}
	graph, err := workflows.DecodeGraph(doc.Graph)
	if err != nil {
		t.Fatal(err)
	}
	graph.Nodes = append(graph.Nodes, workflows.Node{ID: "scope", Title: "Review scope", Description: "Check search boundaries", Assignee: &workflows.Assignee{Type: "member", ID: member}})
	for i := range graph.Edges {
		if graph.Edges[i].Target == "design" {
			graph.Edges[i].Source = "scope"
		}
	}
	graph.Edges = append(graph.Edges, workflows.Edge{ID: "requirements-scope", Source: "requirements", Target: "scope", Kind: "dependency"})
	version := call("PATCH", path, map[string]any{"version": doc.Version, "graph": graph})
	call("POST", path+"/apply", map[string]any{"version": version})
	reconcile := func() map[string]workflows.ExecutionNode {
		s, err := o.Reconcile(ctx, doc.WorkspaceID, doc.ID)
		if err != nil || s.PlanChanged || s.PlanUpdatePending || s.State != workflows.ExecutionActive {
			t.Fatalf("plan did not apply to the active workflow: %+v err=%v", s, err)
		}
		nodes := map[string]workflows.ExecutionNode{}
		for _, n := range s.Nodes {
			nodes[n.NodeID] = n
		}
		return nodes
	}
	nodes := reconcile()
	for id, old := range original {
		if nodes[id].IssueID != old.IssueID {
			t.Fatalf("%s lost Issue %s: %+v", id, old.IssueID, nodes[id])
		}
	}
	if len(nodes) != len(original)+1 || nodes["scope"].IssueID == "" || nodes["scope"].State != workflows.NodeWaiting {
		t.Fatalf("new node not linked and waiting: %+v", nodes)
	}
	updateChildStatus(t, original["requirements"].IssueID, "done")
	nodes = reconcile()
	if nodes["scope"].State != workflows.NodeRunning || nodes["tests"].State != workflows.NodeRunning || nodes["design"].State != workflows.NodeWaiting {
		t.Fatalf("wrong dependencies after inserting scope review: %+v", nodes)
	}
	updateChildStatus(t, nodes["scope"].IssueID, "done")
	nodes = reconcile()
	if nodes["scope"].State != workflows.NodeAccepted || nodes["design"].State != workflows.NodeRunning || nodes["design"].IssueID != original["design"].IssueID {
		t.Fatalf("completing inserted review did not release the original design task: %+v", nodes)
	}
}
