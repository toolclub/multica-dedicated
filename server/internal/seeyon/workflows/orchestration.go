package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Batch the lookup only for nodes that would otherwise appear ready. Do not
// expose the title or identifier of a potentially private prerequisite.
func blockedReadyIssues(ctx context.Context, q *db.Queries, ws pgtype.UUID, nodes []db.SeeyonWorkflowNode) (map[pgtype.UUID]bool, error) {
	var ids []pgtype.UUID
	for _, n := range nodes {
		if n.State == NodeReady && n.IssueID.Valid && !n.RunID.Valid {
			ids = append(ids, n.IssueID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.ListIssueBlockers(ctx, db.ListIssueBlockersParams{WorkspaceID: ws, IssueIds: ids})
	if err != nil {
		return nil, err
	}
	blocked := make(map[pgtype.UUID]bool)
	for _, row := range rows {
		if !row.Closed.Bool {
			blocked[row.IssueID] = true
		}
	}
	return blocked, nil
}

func appliedPlan(ctx context.Context, q *db.Queries, ws, id pgtype.UUID) (db.SeeyonWorkflowDocument, Graph, error) {
	d, e := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: id})
	if errors.Is(e, pgx.ErrNoRows) {
		return d, Graph{}, Fail(404, "workflow_not_found")
	}
	if e != nil {
		return d, Graph{}, e
	}
	if d.Kind != "reference" || d.DeletedAt.Valid {
		return d, Graph{}, Fail(404, "workflow_not_found")
	}
	if !d.ActiveRevision.Valid {
		return d, Graph{}, Fail(409, "workflow_draft_not_applied")
	}
	rev, e := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: id, Revision: d.ActiveRevision.Int32})
	if e != nil {
		return d, Graph{}, e
	}
	g, e := DecodeGraph(rev.Graph)
	return d, g, e
}

func executionFacts(ctx context.Context, q *db.Queries, ws pgtype.UUID, nodes []db.SeeyonWorkflowNode) ([]db.SeeyonWorkflowExecutionFactsRow, error) {
	ids := []pgtype.UUID{}
	for _, n := range nodes {
		if n.IssueID.Valid {
			ids = append(ids, n.IssueID)
		}
	}
	if len(ids) == 0 {
		return []db.SeeyonWorkflowExecutionFactsRow{}, nil
	}
	return q.SeeyonWorkflowExecutionFacts(ctx, db.SeeyonWorkflowExecutionFactsParams{WorkspaceID: ws, IssueIds: ids, RequireStopReceipt: ldapauth.Only()})
}
func putNode(ctx context.Context, q *db.Queries, n db.SeeyonWorkflowNode) error {
	if n.DispatchEpoch < 1 {
		n.DispatchEpoch = 1
	}
	if n.InputRounds == nil {
		n.InputRounds = []byte("{}")
	}
	_, e := q.SeeyonPutWorkflowExecutionNode(ctx, db.SeeyonPutWorkflowExecutionNodeParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID, Round: n.Round, IssueID: n.IssueID, RunID: n.RunID, State: n.State, Reason: n.Reason, InputRounds: n.InputRounds, AcceptedRunID: n.AcceptedRunID, AcceptedIssueRevision: n.AcceptedIssueRevision, DispatchedIssueRevision: n.DispatchedIssueRevision, DispatchEpoch: n.DispatchEpoch, StatusDisposition: n.StatusDisposition, RetainedFromRound: n.RetainedFromRound})
	return e
}

// ValidateManagedGraphBindings keeps editable presentation from retargeting an
// already executing node to another Issue. Removing a node is a plan change.
func ValidateManagedGraphBindings(ctx context.Context, q *db.Queries, ws, id pgtype.UUID, g Graph) error {
	nodes, e := q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return e
	}
	links := map[string]string{}
	for _, n := range nodes {
		if n.IssueID.Valid {
			links[n.NodeID] = str(n.IssueID)
		}
	}
	for _, n := range g.Nodes {
		if issue, ok := links[n.ID]; ok && n.IssueID != "" && n.IssueID != issue {
			return Fail(409, "workflow_issue_binding_locked")
		}
	}
	return nil
}
func (o *Orchestrator) Status(ctx context.Context, ws, id pgtype.UUID) (ExecutionStatus, error) {
	return o.status(ctx, ws, id, true)
}

func (o *Orchestrator) status(ctx context.Context, ws, id pgtype.UUID, includeDisplayDetails bool) (ExecutionStatus, error) {
	d, g, e := appliedPlan(ctx, o.Q, ws, id)
	if e != nil {
		var failure *Failure
		if !errors.As(e, &failure) || failure.ErrorCode != "workflow_draft_not_applied" {
			return ExecutionStatus{}, e
		}
		g, e = DecodeGraph(d.Graph)
		if e != nil {
			return ExecutionStatus{}, e
		}
	}
	displayFacts := func(nodes []db.SeeyonWorkflowNode) ([]db.SeeyonWorkflowExecutionFactsRow, error) {
		rows, err := executionFacts(ctx, o.Q, ws, nodes)
		if !includeDisplayDetails {
			for i := range rows {
				rows[i].InReviewAt = pgtype.Timestamptz{}
			}
		}
		return rows, err
	}
	s := ExecutionStatus{AllowedActions: []string{}, State: "unconfirmed", PlanHash: SemanticPlanHash(d.ProjectID, g), Nodes: []ExecutionNode{}, IssueFacts: []db.SeeyonWorkflowExecutionFactsRow{}}
	execution, e := o.Q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
	if errors.Is(e, pgx.ErrNoRows) {
		if d.OrchestrationRequired {
			s.AllowedActions = append(s.AllowedActions, "confirm")
		}
		unmanaged := make([]db.SeeyonWorkflowNode, 0, len(g.Nodes))
		for _, n := range g.Nodes {
			unmanaged = append(unmanaged, db.SeeyonWorkflowNode{IssueID: uid(n.IssueID)})
		}
		s.IssueFacts, e = displayFacts(unmanaged)
		return s, e
	}
	if e != nil {
		return s, e
	}
	s.ConfirmedPlanHash = execution.PlanHash
	s.PlanChanged = s.PlanHash != execution.PlanHash
	pendingRow, pendingUpdate, planUpdatePending, err := pendingPlanUpdate(ctx, o.Q, ws, id)
	if err != nil {
		return s, err
	}
	if planUpdatePending {
		s.PlanChanged = false
		s.PlanUpdatePending = true
		s.PendingRevision = pendingUpdate.TargetRevision
		s.WaitingRuns, err = workflowWaitingRuns(ctx, o.Q, ws, id, pendingRow, pendingUpdate)
		if err != nil {
			return s, err
		}
	}
	s.State = execution.State
	s.Generation = execution.Generation
	s.AllowedActions = []string{}
	if s.PlanChanged || execution.Reason == "workflow_parent_missing" {
		s.AllowedActions = append(s.AllowedActions, "confirm")
	}
	if execution.State != ExecutionCompleted || planUpdatePending {
		s.AllowedActions = append(s.AllowedActions, "reconcile")
	}
	if execution.State == ExecutionActive {
		s.AllowedActions = append(s.AllowedActions, "pause")
	}
	if execution.State == ExecutionPaused && !s.PlanChanged && execution.Reason != "workflow_parent_missing" {
		s.AllowedActions = append(s.AllowedActions, "resume")
	}
	s.Version = execution.Version
	if execution.Reason != "" {
		s.Blocker = execution.Reason
	}
	s.ConfirmedBy = str(execution.ConfirmedBy)
	failure, e := o.Q.SeeyonLatestWorkflowFailure(ctx, db.SeeyonLatestWorkflowFailureParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return s, e
	}
	if s.Blocker == "" {
		s.Blocker = failure
	}
	if planUpdatePending && pendingRow.Error != "" && pendingRow.Error != reasonPlanUpdatePending {
		s.Blocker = pendingRow.Error
	}
	nodes, e := o.Q.SeeyonListWorkflowExecutionNodes(ctx, db.SeeyonListWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return s, e
	}
	s.IssueFacts, e = displayFacts(nodes)
	if e != nil {
		return s, e
	}
	s.Participation, e = o.Q.SeeyonWorkflowParticipation(ctx, db.SeeyonWorkflowParticipationParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return s, e
	}
	evidence, e := currentAcceptanceEvidence(ctx, o.Q, ws, id)
	if e != nil {
		return s, e
	}
	_, currentReworkNotes := splitWorkflowReworkContext(execution.RequestContext)
	var deliveries map[string][]ReworkDelivery
	if includeDisplayDetails {
		rows, err := o.Q.SeeyonCurrentReworkDeliveries(ctx, db.SeeyonCurrentReworkDeliveriesParams{WorkspaceID: ws, DocumentID: id})
		if err != nil {
			return s, err
		}
		deliveries = make(map[string][]ReworkDelivery)
		for _, row := range rows {
			deliveries[row.NodeID] = append(deliveries[row.NodeID], ReworkDelivery{Reason: row.Reason, Status: row.Status})
		}
	}
	runStates, err := o.Q.SeeyonCurrentWorkflowRunStates(ctx, db.SeeyonCurrentWorkflowRunStatesParams{WorkspaceID: ws, DocumentID: id})
	if err != nil {
		return s, err
	}
	runStatus := make(map[pgtype.UUID]string, len(runStates))
	for _, row := range runStates {
		runStatus[row.RunID] = row.Status
	}
	// During asynchronous Apply, unchanged branches still act on the running
	// plan, just as Accept does before the replacement graph is adopted.
	actionGraph := g
	if planUpdatePending && s.PlanHash != execution.PlanHash {
		actionGraph, e = DecodeGraph(execution.Graph)
		if e != nil {
			return s, e
		}
	}
	projected := dependencyProjection(actionGraph, nodes, s.IssueFacts)
	readiness := indexDependencies(actionGraph, projected)
	blocked, err := blockedReadyIssues(ctx, o.Q, ws, nodes)
	if err != nil {
		return s, err
	}
	for nodeIndex, n := range nodes {
		// Display only. The coordinator will retry the original round as soon
		// as its external dependencies finish.
		if n.State == NodeReady && blocked[n.IssueID] {
			n.State, n.Reason = NodeWaiting, "workflow_waiting_for_predecessor"
		}
		inputs := map[string]int32{}
		if e = json.Unmarshal(n.InputRounds, &inputs); e != nil {
			return s, e
		}
		reason := n.Reason
		if reason == manualCompletionReason || reason == manualBlockReason {
			reason = ""
		}
		if reason == manualReopenReason {
			reason = ""
			if n.State == NodeWaiting {
				reason = "workflow_waiting_for_predecessor"
			}
		}
		if s.PlanChanged {
			reason = "workflow_plan_changed"
		}
		updatingNode := planUpdatePending && stringIn(pendingUpdate.Affected, n.NodeID)
		if updatingNode {
			reason = reasonPlanUpdatePending
		}
		actions := nodeAllowedActions(n.State, s.PlanChanged)
		// Completing an explicitly deferred delivery uses the native status
		// write, including the existing early/manual-completion semantics.
		if !s.PlanChanged && !updatingNode && n.IssueID.Valid && n.StatusDisposition == statusDeferred && n.Reason != ReasonAcceptancePending {
			actions = append(actions, statusAdvance)
		}

		if updatingNode {
			actions = []string{}
			if len(pendingUpdate.ReworkReasons[n.NodeID]) > 0 {
				actions = append(actions, OperationRework)
			}
		}
		if !s.PlanChanged && !updatingNode && n.State == NodeBlocked && hasAcceptedResult(n) {
			actions = []string{OperationRework}
		}
		if !n.IssueID.Valid {
			filtered := []string{}
			for _, action := range actions {
				if action != OperationTakeover {
					filtered = append(filtered, action)
				}
			}
			actions = filtered
		}
		var nodeFact db.SeeyonWorkflowExecutionFactsRow
		busy := false
		acceptReady := false
		for _, f := range s.IssueFacts {
			if f.ID == n.IssueID {
				nodeFact = f
				busy = unsettled(f)
				acceptReady = !coordinationUnsettled(f) && (IssueBehavior(f) == "done" || IssueBehavior(f) == "in_review")
				if !s.PlanChanged && !updatingNode && humanAcceptanceReady(n, f) {
					actions = append(actions, OperationAccept)
					acceptReady = true
				}
			}
		}
		filtered := []string{}
		for _, action := range actions {
			if busy && (action == OperationTakeover || action == OperationRetry) {
				continue
			}
			if action == OperationAccept {
				if !acceptReady || n.Reason == ReasonAcceptancePending {
					continue
				}
				if ready, _ := readiness.ready(n.NodeID); !ready {
					continue
				}
			}
			filtered = append(filtered, action)
		}
		actions = filtered
		if n.Reason == ReasonTakeoverPending {
			actions = []string{}
		}
		var reworkRound *bool
		if n.State != NodeReleased && n.State != NodeRetired {
			restarts := reworkRestartsRound(n)
			reworkRound = &restarts
		}
		requests := nodeReworkRequests(currentReworkNotes, n.NodeID, n.Round)
		// Late amendments stay visible on this card only. They must not
		// enter the accepted dispatch scope shared with successor nodes.
		for _, receipt := range deliveries[n.NodeID] {
			if !stringIn(requests, receipt.Reason) {
				requests = append(requests, receipt.Reason)
			}
		}
		s.Nodes = append(s.Nodes, ExecutionNode{RetainedFromRound: readiness.retainedFrom(&n), ReworkDeliveries: deliveries[n.NodeID], ReworkRestartsRound: reworkRound, PendingReworkRequests: pendingUpdate.ReworkReasons[n.NodeID], ReworkPendingDelivery: !updatingNode && pendingReworkDelivery(n, currentReworkNotes[n.NodeID], nodeFact, runStatus[n.RunID]), DependencyAccepted: projected[nodeIndex].State == NodeAccepted, AcceptanceEvidence: evidence[n.NodeID], RunStatus: runStatus[n.RunID], StatusDisposition: n.StatusDisposition, ReworkRequests: requests, DispatchEpoch: n.DispatchEpoch, NodeID: n.NodeID, Round: n.Round, IssueID: str(n.IssueID), RunID: str(n.RunID), State: n.State, Reason: reason, InputRounds: inputs, AllowedActions: actions})
	}
	if err := populateExecutionAuthorization(ctx, o.Q, d, &s); err != nil {
		return s, err
	}
	return s, nil
}

func (o *Orchestrator) Confirm(ctx context.Context, ws, id, user pgtype.UUID, expectedHash string, consent bool) (ExecutionStatus, error) {
	tx, e := o.TX.Begin(ctx)
	if e != nil {
		return ExecutionStatus{}, e
	}
	defer tx.Rollback(ctx)
	if e = ConfirmInTransaction(ctx, o.Q.WithTx(tx), ws, id, user, expectedHash, consent); e != nil {
		return ExecutionStatus{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return ExecutionStatus{}, e
	}
	if e = o.advancePlanUpdate(ctx, ws, id, false); e != nil {
		return ExecutionStatus{}, e
	}
	return o.Status(ctx, ws, id)
}

// ConfirmInTransaction lets a human confirmation and its originating message
// commit together. The caller must supply its transaction-bound queries.
func ConfirmInTransaction(ctx context.Context, q *db.Queries, ws, id, user pgtype.UUID, expectedHash string, consent bool) error {
	var e error
	if _, e = q.SeeyonWorkflowLockWorkspace(ctx, ws); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			return Fail(404, "workflow_not_found")
		}
		return e
	}
	// The document lock serializes first activation and fixes the applied plan.
	if _, e = q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: ws, ID: id}); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			return Fail(404, "workflow_not_found")
		}
		return e
	}
	d, g, e := appliedPlan(ctx, q, ws, id)
	if e != nil {
		return e
	}
	hash := SemanticPlanHash(d.ProjectID, g)
	if expectedHash == "" || expectedHash != hash {
		return Fail(409, "workflow_plan_changed")
	}
	if !d.OrchestrationRequired {
		return Fail(409, "workflow_legacy_reference_not_managed")
	}
	if !d.ProjectID.Valid {
		return Fail(422, "workflow_project_required")
	}
	if e = ValidateOrchestrationProject(ctx, q, ws, d.ProjectID); e != nil {
		return e
	}
	if len(Validate(g, true)) > 0 {
		return Fail(422, "workflow_incomplete")
	}
	execution, executionErr := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
	if executionErr != nil && !errors.Is(executionErr, pgx.ErrNoRows) {
		return executionErr
	}
	if !existingWorkflowAuthorizationRecovery(ctx) || executionErr != nil {
		if e = ValidateAccess(ctx, q, ws, user, g); e != nil {
			return e
		}
	}
	if _, e = q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: ws, UserID: user}); e != nil {
		return Fail(403, "workflow_originator_required")
	}
	e = executionErr
	requestContext := ""
	if errors.Is(e, pgx.ErrNoRows) || (e == nil && execution.PlanHash != hash && execution.Reason != "workflow_parent_missing") {
		var contextErr error
		requestContext, contextErr = captureRequestContext(ctx, q, d, g)
		if contextErr != nil {
			return contextErr
		}
	}
	if errors.Is(e, pgx.ErrNoRows) {
		return activateConfirmedExecution(ctx, q, d, g, user, hash, consent, requestContext)
	} else if e != nil {
		return e
	} else if execution.PlanHash != hash || execution.Reason == "workflow_parent_missing" {
		if err := QueueAppliedPlanUpdate(ctx, q, d); err != nil {
			return err
		}
		if consent {
			current, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
			if err != nil {
				return err
			}
			return authorizeExecutionInTransaction(ctx, q, current, user, true)
		}
		return nil
	} else if consent && (!execution.CredentialSharingConfirmed || execution.ConfirmedBy != user) {
		return authorizeExecutionInTransaction(ctx, q, execution, user, consent)
	}
	return nil
}

func activateConfirmedExecution(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, g Graph, user pgtype.UUID, hash string, consent bool, requestContext string) error {
	ws, id := d.WorkspaceID, d.ID
	var e error
	// Activation is explicit and cannot resurrect historical completed work.
	initial := []db.SeeyonWorkflowNode{}
	for _, node := range g.Nodes {
		n, err := NextNode(db.SeeyonWorkflowNode{WorkspaceID: ws, DocumentID: id, NodeID: node.ID, IssueID: uid(node.IssueID), InputRounds: []byte("{}")}, node, NodeEvent{Kind: NodeConfirm})
		if err != nil {
			return err
		}
		initial = append(initial, n)
	}
	facts, err := executionFacts(ctx, q, ws, initial)
	if err != nil {
		return err
	}
	for _, f := range facts {
		if unsettled(f) || IssueBehavior(f) == "done" || IssueBehavior(f) == "cancelled" {
			return Fail(409, "workflow_existing_execution_requires_review")
		}
	}
	if d.IssueID.Valid {
		fact, err := parentState(ctx, q, d)
		if err != nil {
			return err
		}
		if fact.Missing {
			return Fail(409, "workflow_parent_missing")
		}
		if fact.Category == issuestatus.CategoryDone || fact.Category == issuestatus.CategoryClosed {
			return Fail(409, "workflow_existing_execution_requires_review")
		}
	}

	next, err := NextExecution(db.SeeyonWorkflowExecution{}, ExecutionEvent{Kind: ExecutionConfirm})
	if err != nil {
		return err
	}
	// Existing linked Issues may contain manually authored context.
	compact := true
	for _, n := range initial {
		if n.IssueID.Valid {
			compact = false
			break
		}
	}
	raw, err := json.Marshal(executionGraph{Graph: g, CompactIssueBrief: compact})
	if err != nil {
		return err
	}
	_, e = q.SeeyonCreateWorkflowExecution(ctx, db.SeeyonCreateWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id, PlanHash: hash, Graph: raw, ConfirmedBy: user, CredentialSharingConfirmed: consent, RequestContext: requestContext, State: next.State})
	if e != nil {
		return e
	}
	for _, n := range initial {
		if e = putNode(ctx, q, n); e != nil {
			return e
		}
	}
	return checkPlanBlockers(ctx, q, ws, id, g, initial)
}
func captureRequestContext(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, g Graph) (string, error) {
	var b strings.Builder
	if g.Description != "" {
		fmt.Fprintf(&b, "Confirmed workflow goal and constraints:\n%s\n\n", g.Description)
	}
	if d.ChatSessionID.Valid {
		// An explicit first-turn start can precede the first assistant proposal.
		actor, _ := ctx.Value(operationActorKey{}).(operationActor)
		conversation, e := q.SeeyonWorkflowRequestContext(ctx, db.SeeyonWorkflowRequestContextParams{WorkspaceID: d.WorkspaceID, ChatSessionID: d.ChatSessionID, DocumentID: d.ID, CurrentTaskID: actor.task})
		if e != nil {
			return "", e
		}
		if conversation.Requests != "" {
			fmt.Fprintf(&b, "Workflow-attached goal and recent human clarifications (scoped conversation excerpts):\n%s\n\n", conversation.Requests)
		}
		if conversation.Proposal != "" {
			fmt.Fprintf(&b, "Proposal shown before confirmation:\n%s\n", conversation.Proposal)
		}
	} else if d.IssueID.Valid {
		issue, e := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: d.WorkspaceID, ID: d.IssueID})
		if e != nil {
			return "", e
		}
		fmt.Fprintf(&b, "Parent request at confirmation:\n%s\n%s\n", issue.Title, issue.Description.String)
	} else {
		prompt, e := q.SeeyonWorkflowQuickCreateRequest(ctx, db.SeeyonWorkflowQuickCreateRequestParams{WorkspaceID: d.WorkspaceID, DocumentID: d.ID, OwnerID: d.OwnerID})
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return "", e
		}
		if e == nil {
			fmt.Fprintf(&b, "Original quick-create request attached to this workflow:\n%s\n", prompt)
		}
	}
	if b.Len() == 0 {
		return "", Fail(422, "workflow_request_context_required")
	}
	if b.Len() > 64*1024 {
		return "", Fail(422, "workflow_request_context_too_large")
	}
	return b.String(), nil
}

func changedClosure(project pgtype.UUID, old, next Graph) map[string]bool {
	changed := map[string]bool{}
	oldNodes := map[string]Node{}
	nextNodes := map[string]Node{}
	for _, n := range old.Nodes {
		oldNodes[n.ID] = n
	}
	for _, n := range next.Nodes {
		nextNodes[n.ID] = n
	}
	for id, n := range oldNodes {
		nn, ok := nextNodes[id]
		if !ok || SemanticPlanHash(project, Graph{Nodes: []Node{n}}) != SemanticPlanHash(project, Graph{Nodes: []Node{nn}}) {
			changed[id] = true
		}
	}
	for id := range nextNodes {
		if _, ok := oldNodes[id]; !ok {
			changed[id] = true
		}
	}
	dependencies := func(g Graph, id string) map[string]string {
		r := map[string]string{}
		for _, e := range g.Edges {
			if e.Kind == "dependency" && e.Target == id {
				r[e.Source] = e.Label
			}
		}
		return r
	}
	for id := range nextNodes {
		if !reflect.DeepEqual(dependencies(old, id), dependencies(next, id)) {
			changed[id] = true
		}
	}
	result := map[string]bool{}
	for id := range changed {
		result[id] = true
		for _, g := range []Graph{old, next} {
			for _, affected := range AffectedNodes(g, id) {
				result[affected] = true
			}
		}
	}
	return result
}
func resetRound(n *db.SeeyonWorkflowNode) {
	n.RetainedFromRound = 0
	n.StatusDisposition = ""
	n.DispatchEpoch++
	n.Round++
	n.State = NodeWaiting
	n.Reason = "workflow_rework_pending"
	n.RunID = pgtype.UUID{}
	n.AcceptedRunID = pgtype.UUID{}
	n.AcceptedIssueRevision = 0
	n.DispatchedIssueRevision = 0
	n.InputRounds = []byte("{}")
}

func ensureNoWorkingOperation(ctx context.Context, q *db.Queries, ws, id pgtype.UUID) error {
	working, e := q.SeeyonHasWorkingWorkflowOperation(ctx, db.SeeyonHasWorkingWorkflowOperationParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return e
	}
	if working {
		return Fail(409, "workflow_operation_in_progress")
	}
	return nil
}

func (o *Orchestrator) Pause(ctx context.Context, ws, id, user pgtype.UUID, version int64, paused bool) (ExecutionStatus, error) {
	tx, e := o.TX.Begin(ctx)
	if e != nil {
		return ExecutionStatus{}, e
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	execution, e := lockConfirmedExecution(ctx, q, ws, id)
	if e != nil {
		return ExecutionStatus{}, e
	}
	if execution.Version != version {
		return ExecutionStatus{}, Fail(409, "workflow_execution_version_conflict")
	}
	state := ExecutionActive
	if paused {
		state = ExecutionPaused
	}
	if execution.State == ExecutionCompleted {
		return ExecutionStatus{}, Fail(409, "workflow_execution_completed")
	}
	kind := ExecutionResume
	if paused {
		kind = ExecutionPause
	}
	d, g, err := appliedExecutionPlan(ctx, q, execution)
	if err != nil {
		return ExecutionStatus{}, err
	}
	next, err := NextExecution(execution, ExecutionEvent{Kind: kind, PlanChanged: SemanticPlanHash(d.ProjectID, g) != execution.PlanHash})
	if err != nil {
		return ExecutionStatus{}, err
	}
	state = next.State
	_, e = q.SeeyonApplyWorkflowExecutionCommand(ctx, db.SeeyonApplyWorkflowExecutionCommandParams{WorkspaceID: ws, DocumentID: id, State: state, Reason: next.Reason})
	if e != nil {
		return ExecutionStatus{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return ExecutionStatus{}, e
	}
	return o.Status(ctx, ws, id)
}

func (o *Orchestrator) Rework(ctx context.Context, ws, id, user pgtype.UUID, version int64, nodeID, reason string) (ExecutionStatus, error) {
	if reason == "" {
		return ExecutionStatus{}, Fail(422, "workflow_rework_reason_required")
	}
	tx, e := o.TX.Begin(ctx)
	if e != nil {
		return ExecutionStatus{}, e
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	if err := q.SeeyonLockReworkIssue(ctx, db.SeeyonLockReworkIssueParams{WorkspaceID: ws, DocumentID: id, NodeID: nodeID}); err != nil {
		return ExecutionStatus{}, err
	}
	execution, e := lockConfirmedExecution(ctx, q, ws, id)
	if e != nil {
		return ExecutionStatus{}, e
	}
	if recorded, err := reworkRequestRecorded(ctx, q, ws, id, version, nodeID, reason); err != nil {
		return ExecutionStatus{}, err
	} else if recorded {
		_ = tx.Rollback(ctx)
		return o.Status(ctx, ws, id)
	}
	d, currentGraph, e := appliedExecutionPlan(ctx, q, execution)
	if e != nil {
		return ExecutionStatus{}, e
	}
	parent, err := reworkParent(ctx, q, d)
	if err != nil {
		return ExecutionStatus{}, err
	}
	sender, _ := o.Executor.(workflowSupplementSender)
	delivery := reworkSupplement{sender: sender}
	if merged, err := coalesceRework(ctx, q, execution, user, nodeID, reason, version, &delivery); err != nil {
		return ExecutionStatus{}, err
	} else if merged {
		if err := tx.Commit(ctx); err != nil {
			return ExecutionStatus{}, err
		}
		delivery.notify()
		return o.Status(ctx, ws, id)
	}

	if SemanticPlanHash(d.ProjectID, currentGraph) != execution.PlanHash {
		return ExecutionStatus{}, Fail(409, "workflow_plan_changed")
	}
	ctx, reduced := limitReworkScope(ctx, nodeID, currentGraph)
	nodeOnly := nodeOnlyRequested(ctx)
	if _, update, pending, err := pendingPlanUpdate(ctx, q, ws, id); err != nil {
		return ExecutionStatus{}, err
	} else if pending && stringIn(update.Affected, nodeID) {
		ctx, limited, err := limitQueuedRework(ctx, q, d, nodeID)
		if err != nil {
			return ExecutionStatus{}, err
		}
		reduced = reduced || limited
		if err := queueWorkflowPlanUpdate(ctx, q, d, reworkTargets(currentGraph, nodeID, nodeOnlyRequested(ctx)), reason, user, nodeID); err != nil {
			return ExecutionStatus{}, err
		}
		if err := recordMergedReworkRequest(ctx, q, execution, user, nodeID, reason, reworkRequestKey(version, nodeID, reason), 0, 0, false, nil); err != nil {
			return ExecutionStatus{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ExecutionStatus{}, err
		}
		return o.reworkReceipt(ctx, ws, id, reduced)
	}
	var reopen *WorkflowOperation
	if parent.Category == issuestatus.CategoryDone {
		reopen = &WorkflowOperation{Key: "reopen_parent:" + reworkRequestKey(version, nodeID, reason), WorkspaceID: ws, DocumentID: id, OriginatorID: user, ParentIssueID: d.IssueID, ProjectID: d.ProjectID, IssueID: d.IssueID, IssueRevision: parent.Issue.Revision, Kind: OperationReopenParent, Generation: execution.Generation + 1, PlanHash: execution.PlanHash}
	}
	if e = ensureNoWorkingOperation(ctx, q, ws, id); e != nil {
		return ExecutionStatus{}, e
	}
	g, e := DecodeGraph(execution.Graph)
	if e != nil {
		return ExecutionStatus{}, e
	}
	ids := reworkTargets(g, nodeID, nodeOnly)
	if len(ids) == 0 {
		return ExecutionStatus{}, Fail(404, "workflow_node_not_found")
	}
	affected := map[string]bool{}
	for _, id := range ids {
		affected[id] = true
	}
	nodes, e := q.SeeyonLockWorkflowExecutionNodes(ctx, db.SeeyonLockWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return ExecutionStatus{}, e
	}
	facts, e := executionFacts(ctx, q, ws, nodes)
	if e != nil {
		return ExecutionStatus{}, e
	}
	for _, n := range nodes {
		if affected[n.NodeID] && n.State != NodeReleased {
			if n.Reason == ReasonTakeoverPending {
				return ExecutionStatus{}, Fail(409, "workflow_operation_in_progress")
			}
			for _, f := range facts {
				if f.ID == n.IssueID && f.UnsettledRuns > 0 {
					return ExecutionStatus{}, Fail(409, "workflow_execution_unsettled")
				}
			}
		}
	}
	for _, n := range nodes {
		if n.NodeID == nodeID && n.State == NodeRetired {
			return ExecutionStatus{}, Fail(409, "workflow_transition_invalid")
		}
	}
	var targetRound int32
	before, _ := json.Marshal(nodes)
	for index, n := range nodes {
		if affected[n.NodeID] {
			next, err := requestNodeRework(n, Node{}, n.NodeID != nodeID, nodeOnly, facts)
			if err != nil {
				return ExecutionStatus{}, err
			}
			n = next
			nodes[index] = n
			if n.NodeID == nodeID {
				targetRound = n.Round
			}
			if e = putNode(ctx, q, n); e != nil {
				return ExecutionStatus{}, e
			}
		}
	}
	contextText := mergeWorkflowReworkContext(execution.RequestContext, execution.RequestContext, g, nodes, map[string][]string{nodeID: {reason}})
	if e = q.SeeyonSetWorkflowRequestContext(ctx, db.SeeyonSetWorkflowRequestContextParams{WorkspaceID: ws, DocumentID: id, RequestContext: contextText}); e != nil {
		return ExecutionStatus{}, e
	}
	if e = q.SeeyonCancelWorkflowNodeOperations(ctx, db.SeeyonCancelWorkflowNodeOperationsParams{WorkspaceID: ws, DocumentID: id, NodeIds: ids}); e != nil {
		return ExecutionStatus{}, e
	}
	if nodeOnly {
		if e = q.SeeyonSupersedeUnsentWorkflowStarts(ctx, db.SeeyonSupersedeUnsentWorkflowStartsParams{WorkspaceID: ws, DocumentID: id, SourceIds: ids}); e != nil {
			return ExecutionStatus{}, e
		}
	}
	if e = q.SeeyonBumpWorkflowGeneration(ctx, db.SeeyonBumpWorkflowGenerationParams{WorkspaceID: ws, DocumentID: id}); e != nil {
		return ExecutionStatus{}, e
	}
	key := reworkRequestKey(version, nodeID, reason)
	payload, _ := json.Marshal(operationAudit(ctx, user, map[string]any{"reason": reason, "actor_id": str(user), "affected_nodes": ids, "node_only": nodeOnly, "previous_nodes": json.RawMessage(before), "node_change_version": execution.Version + 1}))
	if _, e = q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: key, NodeID: nodeID, Round: targetRound, Kind: OperationRework, Payload: payload}); e != nil {
		return ExecutionStatus{}, e
	}
	if e = q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: key, Result: []byte("{}")}); e != nil {
		return ExecutionStatus{}, e
	}
	if reopen != nil {
		raw, _ := json.Marshal(reopen)
		if _, e = q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: reopen.Key, Kind: reopen.Kind, Payload: raw}); e != nil {
			return ExecutionStatus{}, e
		}
	}
	next, err := NextExecution(execution, ExecutionEvent{Kind: ExecutionRework})
	if err != nil {
		return ExecutionStatus{}, err
	}
	state := next.State
	_, e = q.SeeyonApplyWorkflowExecutionCommand(ctx, db.SeeyonApplyWorkflowExecutionCommandParams{WorkspaceID: ws, DocumentID: id, State: state, Reason: next.Reason})
	if e != nil {
		return ExecutionStatus{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return ExecutionStatus{}, e
	}
	return o.reworkReceipt(ctx, ws, id, reduced)
}

func (o *Orchestrator) Accept(ctx context.Context, ws, id, user pgtype.UUID, version int64, nodeID string, round int32, issueRevision int64) (ExecutionStatus, error) {
	return o.accept(ctx, ws, id, user, version, nodeID, round, issueRevision, nil)
}

func (o *Orchestrator) accept(ctx context.Context, ws, id, user pgtype.UUID, version int64, nodeID string, round int32, issueRevision int64, selection *AcceptanceEvidence) (ExecutionStatus, error) {
	tx, e := o.TX.Begin(ctx)
	if e != nil {
		return ExecutionStatus{}, e
	}
	defer tx.Rollback(ctx)
	q := o.Q.WithTx(tx)
	execution, e := lockConfirmedExecution(ctx, q, ws, id)
	if e != nil {
		return ExecutionStatus{}, e
	}
	d, g, e := appliedExecutionPlan(ctx, q, execution)
	if e != nil {
		return ExecutionStatus{}, e
	}
	if SemanticPlanHash(d.ProjectID, g) != execution.PlanHash {
		return ExecutionStatus{}, Fail(409, "workflow_plan_changed")
	}
	nodes, e := q.SeeyonLockWorkflowExecutionNodes(ctx, db.SeeyonLockWorkflowExecutionNodesParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return ExecutionStatus{}, e
	}
	facts, e := executionFacts(ctx, q, ws, nodes)
	if e != nil {
		return ExecutionStatus{}, e
	}
	found := false
	acceptingWorkerReply := false
	for i, n := range nodes {
		if n.NodeID != nodeID {
			continue
		}
		found = true
		pending, err := q.SeeyonWorkflowPlanUpdateAffectsNode(ctx, db.SeeyonWorkflowPlanUpdateAffectsNodeParams{WorkspaceID: ws, DocumentID: id, NodeID: nodeID})
		if err != nil {
			return ExecutionStatus{}, err
		}
		if pending {
			return ExecutionStatus{}, Fail(409, reasonPlanUpdatePending)
		}
		pending, err = q.SeeyonWorkflowNodeAcceptancePending(ctx, db.SeeyonWorkflowNodeAcceptancePendingParams{WorkspaceID: ws, DocumentID: id, NodeID: nodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch})
		if err != nil {
			return ExecutionStatus{}, err
		}
		if n.Reason == ReasonAcceptancePending || pending {
			return ExecutionStatus{}, Fail(409, "workflow_operation_in_progress")
		}
		humanReady := false
		for _, f := range facts {
			if f.ID == n.IssueID {
				humanReady = humanAcceptanceReady(n, f)
			}
		}
		if actor, ok := ctx.Value(operationActorKey{}).(operationActor); ok && actor.task.Valid && execution.State == ExecutionActive && n.Round == round {
			candidate, err := workerReviewReply(ctx, q, ws, id, actor.task, facts)
			if err != nil {
				return ExecutionStatus{}, err
			}
			if candidate.NodeID == n.NodeID && candidate.Revision == issueRevision {
				// Only the explicit acceptance call converts this single reply. A failed check rolls it back.
				count, err := q.SeeyonMarkWorkflowApprovalReply(ctx, db.SeeyonMarkWorkflowApprovalReplyParams{WorkspaceID: ws, DocumentID: id, TaskID: actor.task, NodeID: n.NodeID, Round: n.Round, DispatchEpoch: n.DispatchEpoch})
				if err != nil {
					return ExecutionStatus{}, err
				}
				if count != 1 {
					return ExecutionStatus{}, Fail(409, "workflow_acceptance_stale")
				}
				facts, err = executionFacts(ctx, q, ws, nodes)
				if err != nil {
					return ExecutionStatus{}, err
				}
				if _, err = refreshExecutionNodesFromFacts(ctx, q, g, nodes, facts); err != nil {
					return ExecutionStatus{}, err
				}
				n = nodes[i]
				acceptingWorkerReply = true
			}
		}
		if n.Round != round || (n.State != NodeReview && !humanReady) {
			return ExecutionStatus{}, Fail(409, "workflow_acceptance_stale")
		}
		if ready, _ := dependencyReady(g, nodes, facts, nodeID); !ready {
			return ExecutionStatus{}, Fail(409, "workflow_inputs_stale")
		}
		valid := false
		for _, f := range facts {
			if f.ID == n.IssueID && f.Revision == issueRevision && !coordinationUnsettled(f) && (IssueBehavior(f) == "in_review" || IssueBehavior(f) == "done" || humanReady) {
				valid = true
			}
		}
		if !valid {
			return ExecutionStatus{}, Fail(409, "workflow_acceptance_stale")
		}
		var node Node
		for _, def := range g.Nodes {
			if def.ID == nodeID {
				node = def
			}
		}
		evidence, err := selectedAcceptanceEvidence(ctx, q, n, selection)
		if err != nil {
			return ExecutionStatus{}, err
		}
		operation := WorkflowOperation{AcceptanceEvidence: evidence, Key: fmt.Sprintf("accept:%s:%d:%d:%d:%s", nodeID, round, issueRevision, version, execution.PlanHash), WorkspaceID: ws, DocumentID: id, NodeID: nodeID, Round: round, Kind: OperationAccept, DispatchEpoch: n.DispatchEpoch, Generation: execution.Generation, OriginatorID: user, ParentIssueID: d.IssueID, ProjectID: d.ProjectID, IssueID: n.IssueID, IssueRevision: issueRevision, Node: node, PlanHash: execution.PlanHash, CredentialSharingConfirmed: execution.CredentialSharingConfirmed}
		operation = stampOperationActor(ctx, operation)
		raw, _ := json.Marshal(operation)
		if _, e = q.SeeyonCreateWorkflowOperation(ctx, db.SeeyonCreateWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: operation.Key, NodeID: nodeID, Round: round, Kind: operation.Kind, Payload: raw}); e != nil {
			return ExecutionStatus{}, e
		}
		if n.State == NodeReleased {
			// The native task is already done. Record this review without
			// rewriting it or giving the task back to the plan's assignee.
			n.AcceptedIssueRevision = issueRevision
			n.Reason = manualOwnership
			n.InputRounds, _ = json.Marshal(inputRounds(g, nodes, nodeID))
			if e = q.SeeyonRecordWorkflowOperation(ctx, db.SeeyonRecordWorkflowOperationParams{WorkspaceID: ws, DocumentID: id, OperationKey: operation.Key, Result: []byte("{}")}); e != nil {
				return ExecutionStatus{}, e
			}
		} else {
			// The ordinary acceptance operation performs the native done transition.
			n.State = NodeReview
			n.Reason = ReasonAcceptancePending
		}
		if e = putNode(ctx, q, n); e != nil {
			return ExecutionStatus{}, e
		}
	}
	if !found {
		return ExecutionStatus{}, Fail(404, "workflow_node_not_found")
	}
	e = q.SeeyonBumpWorkflowExecutionVersion(ctx, db.SeeyonBumpWorkflowExecutionVersionParams{WorkspaceID: ws, DocumentID: id})
	if e != nil {
		return ExecutionStatus{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return ExecutionStatus{}, e
	}
	if acceptingWorkerReply {
		return o.Reconcile(ctx, ws, id)
	}
	return o.Status(ctx, ws, id)
}

func lockConfirmedExecution(ctx context.Context, q *db.Queries, ws, id pgtype.UUID) (db.SeeyonWorkflowExecution, error) {
	ex, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: ws, DocumentID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return ex, Fail(409, "workflow_execution_not_confirmed")
	}
	return ex, err
}
