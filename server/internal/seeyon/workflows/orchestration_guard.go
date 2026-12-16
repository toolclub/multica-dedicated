package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type managedOperationKey struct{}
type managedOperation struct {
	issue      pgtype.UUID
	parent     pgtype.UUID
	document   pgtype.UUID
	node       string
	round      int32
	epoch      int64
	generation int64
	kind       string
}

// WithManagedOperation is an in-process capability, never a request header.
// Ordinary authorization still runs before the scoped operation is performed.
func WithManagedOperation(ctx context.Context, op WorkflowOperation) context.Context {
	return context.WithValue(ctx, managedOperationKey{}, managedOperation{issue: op.IssueID, parent: op.ParentIssueID, document: op.DocumentID, node: op.NodeID, round: op.Round, epoch: op.DispatchEpoch, kind: op.Kind, generation: op.Generation})
}

// IsManagedStart prevents the native rerun adapter cancelling the very task
// whose receipt it is recovering after a lost response.
func IsManagedStart(ctx context.Context) bool {
	op, ok := ctx.Value(managedOperationKey{}).(managedOperation)
	return ok && op.epoch > 0 && op.kind == "start"
}

func managedOperationMatches(ctx context.Context, document pgtype.UUID, node string, round int32, epoch int64, kind string) bool {
	op, ok := ctx.Value(managedOperationKey{}).(managedOperation)
	return ok && op.document == document && op.node == node && op.round == round && epoch > 0 && op.epoch == epoch && op.kind == kind
}

func managedNode(ctx context.Context, q *db.Queries, issue db.Issue) (db.SeeyonWorkflowNodeForIssueRow, bool, error) {
	ancestor, err := q.SeeyonWorkflowNodeForDescendantIssue(ctx, db.SeeyonWorkflowNodeForDescendantIssueParams{WorkspaceID: issue.WorkspaceID, ID: issue.ID})
	n := db.SeeyonWorkflowNodeForIssueRow(ancestor)
	if errors.Is(err, pgx.ErrNoRows) {
		return n, false, nil
	}
	return n, err == nil && n.State != "retired" && n.State != "released", err
}

func lockManagedNode(ctx context.Context, q *db.Queries, issue db.Issue) (db.SeeyonWorkflowNodeForIssueRow, bool, error) {
	locked, err := q.SeeyonLockWorkflowNodeForDescendantIssue(ctx, db.SeeyonLockWorkflowNodeForDescendantIssueParams{WorkspaceID: issue.WorkspaceID, ID: issue.ID})
	n := db.SeeyonWorkflowNodeForIssueRow(locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return n, false, nil
	}
	return n, err == nil && n.State != "retired" && n.State != "released", err
}

func managedNodePlan(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNodeForIssueRow, issue db.Issue, requireCurrentPlan bool) (Graph, Node, error) {
	g, err := DecodeGraph(n.Graph)
	if err != nil {
		return g, Node{}, err
	}
	var node Node
	for _, candidate := range g.Nodes {
		if candidate.ID == n.NodeID {
			node = candidate
			break
		}
	}
	if node.ID == "" || node.Assignee == nil {
		return g, node, Fail(409, "workflow_node_not_found")
	}
	d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: n.WorkspaceID, ID: n.DocumentID})
	if err != nil {
		return g, node, err
	}
	rootIssue := issue
	if issue.ID != n.IssueID {
		rootIssue, err = q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: n.IssueID, WorkspaceID: n.WorkspaceID})
		if err != nil {
			return g, node, err
		}
	}
	if d.DeletedAt.Valid || !d.IssueID.Valid || rootIssue.ParentIssueID != d.IssueID || rootIssue.ProjectID != d.ProjectID || issue.ProjectID != d.ProjectID {
		return g, node, Fail(409, "workflow_binding_changed")
	}
	if node.Assignee.Type != rootIssue.AssigneeType.String || uid(node.Assignee.ID) != rootIssue.AssigneeID {
		return g, node, Fail(409, "workflow_assignee_mismatch")
	}
	if err := ValidateOrchestrationProject(ctx, q, n.WorkspaceID, d.ProjectID); err != nil {
		return g, node, err
	}
	if requireCurrentPlan {
		if n.ExecutionState != "active" || !n.ConfirmedBy.Valid {
			return g, node, Fail(409, "workflow_execution_not_active")
		}
		if !d.ActiveRevision.Valid {
			return g, node, Fail(409, "workflow_plan_changed")
		}
		r, err := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
		if err != nil {
			return g, node, err
		}
		active, err := DecodeGraph(r.Graph)
		if err != nil {
			return g, node, err
		}
		if SemanticPlanHash(d.ProjectID, active) != n.PlanHash {
			_, _, pending, err := pendingPlanUpdate(ctx, q, n.WorkspaceID, n.DocumentID)
			if err != nil {
				return g, node, err
			}
			if !pending {
				return g, node, Fail(409, "workflow_plan_changed")
			}
			if err := guardPendingPlanNode(ctx, q, n); err != nil {
				return g, node, err
			}
		}
	}
	if issue.ID != n.IssueID {
		// A squad owns its internal delegation. Descendants inherit the work
		// round, not the leader's identity or its final human acceptance gate.
		node.Assignee = &Assignee{Type: issue.AssigneeType.String, ID: str(issue.AssigneeID)}
		node.RequiresConfirmation = false
	}
	return g, node, nil
}

func managedRunMatches(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNodeForIssueRow, taskID pgtype.UUID) error {
	run, err := q.SeeyonGetWorkflowRun(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Fail(409, "workflow_run_not_bound")
	}
	if err != nil {
		return err
	}
	if run.WorkspaceID != n.WorkspaceID || run.DocumentID != n.DocumentID || run.NodeID != n.NodeID || run.Round != n.Round {
		return Fail(409, "workflow_stale_round")
	}
	if run.DispatchEpoch != n.DispatchEpoch {
		return Fail(409, "workflow_stale_dispatch")
	}
	return nil
}

// validateManagedDependencies rechecks real Issues at the mutation boundary;
// a cached accepted node cannot hide a cancellation between reconciliation ticks.
func validateManagedDependencies(ctx context.Context, q *db.Queries, g Graph, nodes []db.SeeyonWorkflowNode, n db.SeeyonWorkflowNodeForIssueRow) error {
	ancestors := indexDependencies(g, nodes).requiredPredecessors(n.NodeID)
	ids := []pgtype.UUID{}
	satisfiedMissing := 0
	released := map[pgtype.UUID]bool{}
	manual := map[pgtype.UUID]bool{}
	dispositions := map[pgtype.UUID]string{}
	byIssue := map[pgtype.UUID]string{}
	for _, predecessor := range nodes {
		if ancestors[predecessor.NodeID] {
			if !predecessor.IssueID.Valid && (predecessor.State == NodeAccepted || (predecessor.State == NodeReleased && predecessor.AcceptedIssueRevision > 0)) {
				satisfiedMissing++
				continue
			}
			released[predecessor.IssueID] = predecessor.State == NodeReleased
			manual[predecessor.IssueID] = manuallyCompleted(predecessor)
			dispositions[predecessor.IssueID] = predecessor.StatusDisposition
			if (predecessor.State != NodeAccepted && predecessor.State != NodeReleased) || !predecessor.IssueID.Valid {
				return Fail(409, "workflow_dependencies_not_ready")
			}
			ids = append(ids, predecessor.IssueID)
			byIssue[predecessor.IssueID] = predecessor.NodeID
		}
	}
	// The coordinator can claim a start just before a manual wait is added.
	// Include that wait in the existing readiness check under the issue lock.
	var blocked bool
	if IsManagedStart(ctx) {
		var err error
		blocked, err = q.HasOpenIssueBlockers(ctx, db.HasOpenIssueBlockersParams{WorkspaceID: n.WorkspaceID, IssueID: n.IssueID})
		if err != nil {
			return err
		}
	}
	if blocked || len(ids)+satisfiedMissing != len(ancestors) {
		return Fail(409, "workflow_dependencies_not_ready")
	}
	if len(ids) == 0 {
		if ready, _ := dependencyReady(g, nodes, nil, n.NodeID); !ready {
			return Fail(409, "workflow_dependencies_not_ready")
		}
		return nil
	}
	facts, err := q.SeeyonWorkflowExecutionFacts(ctx, db.SeeyonWorkflowExecutionFactsParams{WorkspaceID: n.WorkspaceID, IssueIds: ids, RequireStopReceipt: ldapauth.Only()})
	if err != nil {
		return err
	}
	if len(facts) != len(ids) {
		return Fail(409, "workflow_dependencies_not_ready")
	}
	document, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: n.WorkspaceID, ID: n.DocumentID})
	if err != nil {
		return err
	}
	planned := map[string]Node{}
	for _, node := range g.Nodes {
		planned[node.ID] = node
	}
	if ready, _ := dependencyReady(g, nodes, facts, n.NodeID); !ready {
		return Fail(409, "workflow_dependencies_not_ready")
	}
	for _, fact := range facts {
		if (fact.Category != "done" && !acceptancePreservedInCategory(dispositions[fact.ID], fact.Category)) || coordinationUnsettled(fact) {
			return Fail(409, "workflow_dependencies_not_ready")
		}
		predecessor := planned[byIssue[fact.ID]]
		if !released[fact.ID] && (fact.ProjectID != document.ProjectID || (!manual[fact.ID] && !assigneeMatches(predecessor, fact))) {
			return Fail(409, "workflow_dependencies_not_ready")
		}
	}
	return nil
}

// GuardManagedIssueUpdate rejects transitions that bypass coordination while
// allowing the current worker to report its own progress and deliverables.
func GuardManagedIssueUpdate(ctx context.Context, q *db.Queries, current db.Issue, p db.UpdateIssueParams) error {
	if err := lockExecutionForStatusReopen(ctx, q, current, p); err != nil {
		return err
	}
	n, managed, err := lockManagedNode(ctx, q, current)
	if err != nil {
		return err
	}
	if err := guardManagedOperationEpoch(ctx, n); err != nil {
		return err
	}
	if statusIntent(ctx).observed() && (!managed || n.IssueID != current.ID) {
		return Fail(409, "workflow_binding_changed")
	}
	if !managed {
		if err := guardBoundWorkflowRun(ctx, q, n, p.SourceTaskID); err != nil {
			return err
		}
		return guardManagedParentUpdate(ctx, q, current, p)
	}
	if managedOperationMatches(ctx, n.DocumentID, n.NodeID, n.Round, n.DispatchEpoch, "takeover") {
		if current.ID != n.IssueID || p.ProjectID != current.ProjectID || p.ParentIssueID != current.ParentIssueID || p.AssigneeType.String != "member" || !p.AssigneeID.Valid || (p.Status.Valid && p.Status.String != current.Status) {
			return Fail(409, "workflow_managed_assignment")
		}
		if _, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: current.WorkspaceID, UserID: p.AssigneeID}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Fail(409, "workflow_originator_unavailable")
			}
			return err
		}
		return nil
	}
	start := managedOperationMatches(ctx, n.DocumentID, n.NodeID, n.Round, n.DispatchEpoch, "start")
	if start && n.DispatchedIssueRevision > 0 {
		return Fail(409, "workflow_start_already_applied")
	}
	parentRebind := false
	if start && current.ID == n.IssueID && !current.ParentIssueID.Valid && p.ParentIssueID.Valid {
		doc, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: n.WorkspaceID, ID: n.DocumentID})
		if err != nil {
			return err
		}
		parentRebind = doc.IssueID == p.ParentIssueID
	}
	if p.ProjectID != current.ProjectID || (p.ParentIssueID != current.ParentIssueID && !parentRebind) || (!start && current.ID == n.IssueID && (p.AssigneeType != current.AssigneeType || p.AssigneeID != current.AssigneeID)) {
		return Fail(409, "workflow_managed_assignment")
	}
	coordinator, err := coordinatingStatusTask(ctx, q, p.SourceTaskID, n.WorkspaceID, n.DocumentID)
	if err != nil {
		return err
	}
	if p.SourceTaskID.Valid && !coordinator {
		if err := managedRunMatches(ctx, q, n, p.SourceTaskID); err != nil {
			return err
		}
		if current.ID == n.IssueID && p.Status.Valid && p.Status.String != current.Status {
			if supplemental, err := supplementalWorkflowRun(ctx, q, p.SourceTaskID); err != nil {
				return err
			} else if supplemental {
				return Fail(409, "workflow_transition_requires_coordination")
			}
		}
	}
	if coordinator && p.Status.Valid && p.Status.String != current.Status {
		run, err := q.SeeyonGetWorkflowRun(ctx, p.SourceTaskID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && run.DocumentID == n.DocumentID && run.NodeID == n.NodeID {
			if err := guardBoundWorkflowRun(ctx, q, n, p.SourceTaskID); err != nil {
				return err
			}
		}
	}
	if p.Status.Valid && (p.Status.String != current.Status || (statusIntent(ctx).Mode == statusAdvance && n.StatusDisposition != "")) {
		if err := guardPendingPlanNode(ctx, q, n); err != nil {
			return err
		}
	}
	if !p.Status.Valid {
		return nil
	}
	accept := managedOperationMatches(ctx, n.DocumentID, n.NodeID, n.Round, n.DispatchEpoch, "accept")
	// A human choosing done, or a delegated coordinator doing so, is an
	// explicit completion action. Formal workers still submit for review.
	if accept {
		if _, _, err := managedNodePlan(ctx, q, n, current, false); err != nil {
			return err
		}
		targetCategory, err := issuestatus.CategoryWithError(ctx, q, current.WorkspaceID, p.Status.String)
		if err != nil {
			return err
		}
		if n.State != "review" || targetCategory != issuestatus.CategoryDone {
			return Fail(409, "workflow_transition_requires_coordination")
		}
		return nil
	}
	if start {
		candidate := current
		candidate.AssigneeType, candidate.AssigneeID = p.AssigneeType, p.AssigneeID
		candidate.ParentIssueID = p.ParentIssueID
		g, _, err := managedNodePlan(ctx, q, n, candidate, true)
		if err != nil {
			return err
		}
		nodes, err := q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID})
		if err != nil {
			return err
		}
		if err := validateManagedDependencies(ctx, q, g, nodes, n); err != nil {
			return err
		}
		return nil
	}
	if current.ID == n.IssueID && (!p.SourceTaskID.Valid || coordinator) {
		return checkStatusObservation(ctx, q, n, current, p)
	}
	if _, _, err := managedNodePlan(ctx, q, n, current, false); err != nil {
		return err
	}
	if p.Status.String == current.Status {
		return nil
	}
	if n.State == NodeAccepted && current.ID != n.IssueID {
		if supplemental, err := supplementalWorkflowRun(ctx, q, p.SourceTaskID); err != nil {
			return err
		} else if supplemental {
			return nil
		}
	}
	if n.State != "running" && n.State != "review" {
		return Fail(409, "workflow_transition_requires_coordination")
	}
	// Execution workers can report delivery but may not reopen a terminal Issue.
	category, err := issuestatus.CategoryWithError(ctx, q, current.WorkspaceID, current.Status)
	if err != nil {
		return err
	}
	if current.ID == n.IssueID && (category == issuestatus.CategoryDone || category == issuestatus.CategoryClosed) {
		return Fail(409, "workflow_rework_required")
	}
	return nil
}

// RecordManagedIssueUpdate commits the promotion receipt with the Issue write.
// A lost response cannot turn a later human completion back into todo.
func RecordManagedIssueUpdate(ctx context.Context, q *db.Queries, issue db.Issue, sourceTask pgtype.UUID, statusWritten bool) error {
	relevant, err := issueGuardRelevant(ctx, q, issue.WorkspaceID, issue.ID)
	if err != nil || !relevant {
		return err
	}
	if statusWritten {
		if err := recordManagedDelivery(ctx, q, issue, sourceTask); err != nil {
			return err
		}
	}
	if err := recordManagedParentUpdate(ctx, q, issue); err != nil {
		return err
	}
	op, ok := ctx.Value(managedOperationKey{}).(managedOperation)
	if !ok || op.kind != "start" {
		return nil
	}
	n, err := q.SeeyonGetWorkflowExecutionNodeForIssue(ctx, db.SeeyonGetWorkflowExecutionNodeForIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil {
		return err
	}
	if n.DocumentID != op.document || n.NodeID != op.node || n.Round != op.round || n.DispatchEpoch != op.epoch {
		return Fail(409, "workflow_stale_round")
	}
	_, err = q.SeeyonStampWorkflowPromotion(ctx, db.SeeyonStampWorkflowPromotionParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchedIssueRevision: issue.Revision, DispatchEpoch: n.DispatchEpoch})
	if errors.Is(err, pgx.ErrNoRows) {
		return Fail(409, "workflow_start_already_applied")
	}
	return err
}

// CreateManagedAgentTask must be called in the task INSERT's transaction.
// Binding the run before commit prevents a fast daemon claiming an unbound run.
func CreateManagedAgentTask(ctx context.Context, q *db.Queries, p db.CreateAgentTaskParams) (db.AgentTaskQueue, error) {
	return createManagedAgentTask(ctx, q, p, managedTaskOrdinary, func() (db.AgentTaskQueue, error) { return q.CreateAgentTask(ctx, p) })
}

func CreateManagedDeferredAgentTask(ctx context.Context, q *db.Queries, p db.CreateAgentTaskParams, deferred db.CreateDeferredChannelIssueTaskParams) (db.AgentTaskQueue, error) {
	return createManagedAgentTask(ctx, q, p, managedTaskOrdinary, func() (db.AgentTaskQueue, error) { return q.CreateDeferredChannelIssueTask(ctx, deferred) })
}

type managedTaskTrigger uint8

const (
	managedTaskOrdinary managedTaskTrigger = iota
	managedTaskWakeup
)

func createManagedAgentTask(ctx context.Context, q *db.Queries, p db.CreateAgentTaskParams, trigger managedTaskTrigger, create func() (db.AgentTaskQueue, error)) (db.AgentTaskQueue, error) {
	if !p.IssueID.Valid {
		return create()
	}
	issue, err := q.GetIssue(ctx, p.IssueID)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	n, managed, err := managedNode(ctx, q, issue)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	if trigger == managedTaskWakeup && n.DocumentID.Valid && (terminalNodeState(n.State) || n.StatusDisposition == statusDeferred || n.ExecutionState == ExecutionCompleted) {
		return db.AgentTaskQueue{}, &suppressedWakeup{code: "workflow_node_not_runnable"}
	}
	if err := guardManagedOperationEpoch(ctx, n); err != nil {
		return db.AgentTaskQueue{}, err
	}
	source := p.DelegatedFromTaskID
	if raw, ok := ctx.Value(taskSelectionKey{}).(string); ok && raw != "" {
		source = uid(raw)
	}
	if err := guardBoundWorkflowRun(ctx, q, n, source); err != nil {
		return db.AgentTaskQueue{}, err
	}
	if !managed {
		return create()
	}
	// Match the core task writer's workspace/owner order before locking the
	// feature row, so Issue edits and workspace teardown cannot invert locks.
	owners, err := q.SeeyonLockWorkflowTaskOwners(ctx, db.SeeyonLockWorkflowTaskOwnersParams{AgentID: p.AgentID, IssueID: p.IssueID, RuntimeID: p.RuntimeID, WorkspaceID: issue.WorkspaceID})
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	if !owners {
		return db.AgentTaskQueue{}, Fail(409, "workflow_binding_changed")
	}
	n, managed, err = lockManagedNode(ctx, q, issue)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	// The source grant checked before locking may have been revoked while
	// waiting. Supplemental delegation must not adopt the new node epoch.
	if err := guardBoundWorkflowRun(ctx, q, n, source); err != nil {
		return db.AgentTaskQueue{}, err
	}
	if trigger == managedTaskWakeup && n.DocumentID.Valid && (terminalNodeState(n.State) || n.StatusDisposition == statusDeferred || n.ExecutionState == ExecutionCompleted) {
		return db.AgentTaskQueue{}, &suppressedWakeup{code: "workflow_node_not_runnable"}
	}
	if err := guardManagedOperationEpoch(ctx, n); err != nil {
		return db.AgentTaskQueue{}, err
	}
	if !managed {
		return db.AgentTaskQueue{}, Fail(409, "workflow_binding_changed")
	}
	if p.RerunOfTaskID.Valid {
		original, err := validateNamedWorkflowRerun(ctx, q, n, issue, p.RerunOfTaskID)
		if err != nil {
			return db.AgentTaskQueue{}, err
		}
		if original.AgentID != p.AgentID {
			return db.AgentTaskQueue{}, Fail(409, "workflow_run_not_bound")
		}
	}
	start := managedOperationMatches(ctx, n.DocumentID, n.NodeID, n.Round, n.DispatchEpoch, "start")
	g, node, err := managedNodePlan(ctx, q, n, issue, start)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	supplemental, err := supplementalTrigger(ctx, q, n, node, p, trigger)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	if !supplemental {
		if err := guardPendingPlanNode(ctx, q, n); err != nil {
			return db.AgentTaskQueue{}, err
		}
		if err := managedTaskAssignee(ctx, q, node, p.AgentID, p.SquadID); err != nil {
			return db.AgentTaskQueue{}, err
		}
	}
	if supplemental && !supplementalExecutionAllowed(n.ExecutionState) {
		return db.AgentTaskQueue{}, Fail(409, "workflow_execution_not_active")
	}
	resumeContributor := !supplemental && (p.TriggerCommentID.Valid || p.RerunOfTaskID.Valid) && issue.ID == n.IssueID && contributorFollowupCanResume(n)
	if start {
		if n.RunID.Valid {
			return q.GetAgentTask(ctx, n.RunID)
		}
		nodes, err := q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID})
		if err != nil {
			return db.AgentTaskQueue{}, err
		}
		if err := validateManagedDependencies(ctx, q, g, nodes, n); err != nil {
			return db.AgentTaskQueue{}, err
		}
	} else if !supplemental {
		if n.ExecutionState != "active" && n.ExecutionState != "paused" {
			return db.AgentTaskQueue{}, Fail(409, "workflow_execution_not_active")
		}
		// Follow-up conversation can continue the current assignment, but it
		// cannot activate a waiting node or silently start a fresh work round.
		followUp := p.TriggerCommentID.Valid || p.RerunOfTaskID.Valid || trigger == managedTaskWakeup
		if (issue.ID == n.IssueID && !followUp) || (n.State != "running" && n.State != "review" && !resumeContributor) {
			return db.AgentTaskQueue{}, Fail(409, "workflow_transition_requires_coordination")
		}
		if source, ok := ctx.Value(taskSelectionKey{}).(string); ok && source != "" {
			if err := managedRunMatches(ctx, q, n, uid(source)); err != nil {
				return db.AgentTaskQueue{}, err
			}
		} else if p.DelegatedFromTaskID.Valid {
			if err := managedRunMatches(ctx, q, n, p.DelegatedFromTaskID); err != nil {
				return db.AgentTaskQueue{}, err
			}
		}
	}
	task, err := create()
	if err != nil {
		return task, err
	}
	if supplemental {
		err = q.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: task.ID, WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch})
		return task, err
	}
	recordReplyRevision := n.State == NodeReview && trigger == managedTaskOrdinary && p.TriggerCommentID.Valid && !source.Valid && !p.RerunOfTaskID.Valid && issue.ID == n.IssueID
	err = q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: task.ID, WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch, CaptureMemberReply: recordReplyRevision})
	if err == nil && resumeContributor {
		err = resumeContributorFollowup(ctx, q, n, task)
	}
	if err == nil && start {
		_, err = q.SeeyonSetWorkflowNodeRun(ctx, db.SeeyonSetWorkflowNodeRunParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, RunID: task.ID, DispatchEpoch: n.DispatchEpoch})
	}
	return task, err
}

// BindManagedRetry carries the original round; it never adopts a newer round.
func BindManagedRetry(ctx context.Context, q *db.Queries, parent, retry db.AgentTaskQueue) error {
	if !parent.IssueID.Valid {
		return nil
	}
	issue, err := q.GetIssue(ctx, parent.IssueID)
	if err != nil {
		return err
	}
	n, managed, err := managedNode(ctx, q, issue)
	if err != nil {
		return err
	}
	if err := guardBoundWorkflowRun(ctx, q, n, parent.ID); err != nil {
		return err
	}
	if !managed {
		return nil
	}
	if err := managedRunMatches(ctx, q, n, parent.ID); err != nil {
		return err
	}
	if supplemental, err := supplementalWorkflowRun(ctx, q, parent.ID); err != nil {
		return err
	} else if supplemental {
		return q.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: retry.ID, WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch})
	}
	if err := guardPendingPlanNode(ctx, q, n); err != nil {
		return err
	}
	return q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: retry.ID, WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch})
}

// GuardManagedRerun runs before the ordinary rerun path cancels pending tasks.
func GuardManagedRerun(ctx context.Context, q *db.Queries, issue db.Issue, namedSources ...pgtype.UUID) error {
	n, managed, err := managedNode(ctx, q, issue)
	if err != nil {
		return err
	}
	if err := guardManagedOperationEpoch(ctx, n); err != nil {
		return err
	}
	source := pgtype.UUID{}
	if raw, ok := ctx.Value(taskSelectionKey{}).(string); ok {
		source = uid(raw)
	}
	if err := guardBoundWorkflowRun(ctx, q, n, source); err != nil {
		return err
	}
	if !managed {
		return nil
	}
	if len(namedSources) > 0 && namedSources[0].Valid {
		original, err := validateNamedWorkflowRerun(ctx, q, n, issue, namedSources[0])
		if err != nil {
			return err
		}
		_, _, err = managedNodePlan(ctx, q, n, issue, false)
		if err != nil {
			return err
		}
		supplemental, err := supplementalWorkflowRun(ctx, q, original.ID)
		if err != nil {
			return err
		}
		if n.State == NodeAccepted || supplemental {
			if supplementalNodeAllowed(n.State) && supplementalExecutionAllowed(n.ExecutionState) {
				return nil
			}
			return Fail(409, "workflow_execution_not_active")
		}
		if err := guardPendingPlanNode(ctx, q, n); err != nil {
			return err
		}
		if n.ExecutionState != ExecutionActive && n.ExecutionState != ExecutionPaused {
			return Fail(409, "workflow_execution_not_active")
		}
		if n.State == NodeRunning || n.State == NodeReview || contributorFollowupCanResume(n) {
			return nil
		}
		return Fail(409, "workflow_rework_required")
	}
	if issue.ID != n.IssueID && (n.State == "running" || n.State == "review") {
		if source, ok := ctx.Value(taskSelectionKey{}).(string); ok && source != "" {
			if err := managedRunMatches(ctx, q, n, uid(source)); err != nil {
				return err
			}
		}
		_, _, err := managedNodePlan(ctx, q, n, issue, false)
		return err
	}
	if !managedOperationMatches(ctx, n.DocumentID, n.NodeID, n.Round, n.DispatchEpoch, "start") {
		return Fail(409, "workflow_rework_required")
	}
	return nil
}

// GuardManagedTaskClaim is also checked at start: a queued payload cannot
// acquire the latest round merely by being claimed after a plan change.
func GuardManagedTaskClaim(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) error {
	if !task.IssueID.Valid {
		return nil
	}
	if task.WorkspaceID.Valid {
		relevant, err := q.SeeyonWorkflowIssueGuardRelevant(ctx, db.SeeyonWorkflowIssueGuardRelevantParams{WorkspaceID: task.WorkspaceID, ID: task.IssueID})
		if err != nil || !relevant {
			return err
		}
	}
	issue, err := q.GetIssue(ctx, task.IssueID)
	if err != nil {
		return err
	}
	n, managed, err := managedNode(ctx, q, issue)
	if err != nil {
		return err
	}
	if err := guardBoundWorkflowRun(ctx, q, n, task.ID); err != nil {
		return err
	}
	if !managed {
		return nil
	}
	if err := managedRunMatches(ctx, q, n, task.ID); err != nil {
		return err
	}
	if supplemental, err := supplementalWorkflowRun(ctx, q, task.ID); err != nil {
		return err
	} else if supplemental {
		if !supplementalNodeAllowed(n.State) || !supplementalExecutionAllowed(n.ExecutionState) {
			return Fail(409, "workflow_node_not_runnable")
		}
		if task.IssueID != n.IssueID && n.State != NodeRunning && n.State != NodeReview && n.State != NodeAccepted {
			return Fail(409, "workflow_node_not_runnable")
		}
		_, _, err := managedNodePlan(ctx, q, n, issue, false)
		return err
	}
	if err := guardPendingPlanNode(ctx, q, n); err != nil {
		return err
	}
	if n.State != "ready" && n.State != "running" && n.State != "review" && !(task.TriggerCommentID.Valid && task.IssueID == n.IssueID && contributorFollowupCanResume(n)) {
		return Fail(409, "workflow_node_not_runnable")
	}
	if n.ExecutionState != "active" && n.ExecutionState != "paused" {
		return Fail(409, "workflow_execution_not_active")
	}
	// A pause stops future orchestration, not work whose start was durably
	// authorized already. The immutable run binding still fences rework.
	g, node, err := managedNodePlan(ctx, q, n, issue, false)
	if err != nil {
		return err
	}
	nodes, err := q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID})
	if err != nil {
		return err
	}
	if err := validateManagedDependencies(ctx, q, g, nodes, n); err != nil {
		return err
	}
	return managedTaskAssignee(ctx, q, node, task.AgentID, task.SquadID)
}

// GuardManagedTaskReport fences service-derived Issue updates as well as CLI
// writes. A current run may settle after pausing or editing the reference, but
// a previous round can only retain its own execution history.
func GuardManagedTaskReport(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) error {
	if !task.IssueID.Valid {
		return nil
	}
	if task.WorkspaceID.Valid {
		relevant, err := q.SeeyonWorkflowIssueGuardRelevant(ctx, db.SeeyonWorkflowIssueGuardRelevantParams{WorkspaceID: task.WorkspaceID, ID: task.IssueID})
		if err != nil || !relevant {
			return err
		}
	}
	issue, err := q.GetIssue(ctx, task.IssueID)
	if err != nil {
		return err
	}
	n, managed, err := lockManagedNode(ctx, q, issue)
	if err != nil {
		return err
	}
	if err := guardBoundWorkflowRun(ctx, q, n, task.ID); err != nil {
		return err
	}
	if !managed {
		return nil
	}
	if err := managedRunMatches(ctx, q, n, task.ID); err != nil {
		return err
	}
	_, _, err = managedNodePlan(ctx, q, n, issue, false)
	return err
}

func UpdateDerivedIssueStatus(ctx context.Context, q *db.Queries, p db.UpdateIssueStatusParams) (db.Issue, error) {
	current, err := q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: p.ID, WorkspaceID: p.WorkspaceID})
	if err != nil {
		return db.Issue{}, err
	}
	if p.SourceTaskID.Valid {
		task, err := q.GetAgentTask(ctx, p.SourceTaskID)
		if err != nil {
			return db.Issue{}, err
		}
		if err := GuardManagedTaskReport(ctx, q, task); err != nil {
			return db.Issue{}, err
		}
		preserve, err := PreserveSupplementalIssueStatus(ctx, q, task)
		if err != nil {
			return db.Issue{}, err
		}
		if preserve {
			return current, nil
		}
		n, managed, err := managedNode(ctx, q, current)
		if err != nil {
			return db.Issue{}, err
		}
		if managed && (n.State == NodeAccepted || n.StatusDisposition == statusDeferred) && n.IssueID == current.ID {
			return current, nil
		}
	}
	return q.UpdateIssueStatus(ctx, p)
}

func managedTaskAssignee(ctx context.Context, q *db.Queries, node Node, agent, squad pgtype.UUID) error {
	if node.Assignee.Type == "agent" && uid(node.Assignee.ID) == agent {
		return nil
	}
	if node.Assignee.Type == "squad" {
		plannedSquad := uid(node.Assignee.ID)
		if squad.Valid && plannedSquad != squad {
			return Fail(409, "workflow_assignee_mismatch")
		}
		s, err := q.GetSquad(ctx, plannedSquad)
		if err != nil {
			return err
		}
		if s.LeaderID == agent {
			return nil
		}
		member, err := q.IsSquadMember(ctx, db.IsSquadMemberParams{SquadID: plannedSquad, MemberType: "agent", MemberID: agent})
		if err != nil {
			return err
		}
		if member {
			return nil
		}
	}
	return Fail(409, "workflow_assignee_mismatch")
}

// recordManagedDelivery preserves the actor at the write boundary; polling cannot
// distinguish a human acceptance from an agent reporting its own completion.
func recordManagedDelivery(ctx context.Context, q *db.Queries, issue db.Issue, source pgtype.UUID) error {
	managed, ok, err := lockManagedNode(ctx, q, issue)
	if err == nil && managed.State == NodeReleased && managed.IssueID == issue.ID && managed.Reason == manualReviewRequired {
		// A manually reopened task will supply a fresh completion of its own.
		category, err := issuestatus.CategoryWithError(ctx, q, issue.WorkspaceID, issue.Status)
		if err != nil || category == issuestatus.CategoryDone {
			return err
		}
		n, err := q.SeeyonGetWorkflowExecutionNodeForIssue(ctx, db.SeeyonGetWorkflowExecutionNodeForIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
		if err != nil {
			return err
		}
		n.Reason = manualOwnership
		return putNode(ctx, q, n)
	}
	if err != nil || !ok || managed.IssueID != issue.ID {
		return err
	}
	// The durable acceptance operation owns its own final node receipt.
	if _, internal := ctx.Value(managedOperationKey{}).(managedOperation); internal {
		return nil
	}
	behavior, err := issuestatus.CategoryWithError(ctx, q, issue.WorkspaceID, issue.Status)
	if err != nil {
		return err
	}
	coordinator, err := coordinatingStatusTask(ctx, q, source, managed.WorkspaceID, managed.DocumentID)
	if err != nil {
		return err
	}
	n, err := q.SeeyonGetWorkflowExecutionNodeForIssue(ctx, db.SeeyonGetWorkflowExecutionNodeForIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil {
		return err
	}
	if !source.Valid || coordinator {
		if handled, err := recordStatusDisposition(ctx, q, issue, managed, n, behavior); handled || err != nil {
			return err
		}
		if memo, _ := ctx.Value(issueGuardContextKey{}).(*issueGuardScope); memo != nil && memo.previousStatus == issue.Status && behavior != issuestatus.CategoryDone {
			return nil
		}
		return recordExplicitNodeStatus(ctx, q, issue, managed, n, behavior)
	}
	if n.StatusDisposition == statusDeferred || behavior != issuestatus.CategoryDone || (n.State != NodeRunning && n.State != NodeReview) {
		return nil
	}
	_, def, err := managedNodePlan(ctx, q, managed, issue, false)
	if err != nil {
		return err
	}
	next, err := NextNode(n, def, NodeEvent{Kind: NodeIssueDone, Agent: true})
	if err != nil {
		return err
	}
	return putNode(ctx, q, next)
}

// guardBoundWorkflowRun leaves ordinary unbound tasks on their native path,
// while preserving revocation after release, retirement, or Issue unlinking.
func guardBoundWorkflowRun(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNodeForIssueRow, task pgtype.UUID) error {
	if !task.Valid {
		return nil
	}
	run, err := q.SeeyonGetWorkflowRun(ctx, task)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !n.DocumentID.Valid || run.WorkspaceID != n.WorkspaceID || run.DocumentID != n.DocumentID || run.NodeID != n.NodeID || run.Round != n.Round {
		return Fail(409, "workflow_stale_round")
	}
	if run.DispatchEpoch != n.DispatchEpoch {
		return Fail(409, "workflow_stale_dispatch")
	}
	return nil
}

func guardManagedOperationEpoch(ctx context.Context, n db.SeeyonWorkflowNodeForIssueRow) error {
	op, ok := ctx.Value(managedOperationKey{}).(managedOperation)
	if !ok || op.node == "" {
		return nil
	}
	if !n.DocumentID.Valid || op.document != n.DocumentID || op.node != n.NodeID || op.round != n.Round {
		return Fail(409, "workflow_stale_round")
	}
	if op.epoch <= 0 || op.epoch != n.DispatchEpoch {
		return Fail(409, "workflow_stale_dispatch")
	}
	return nil
}
