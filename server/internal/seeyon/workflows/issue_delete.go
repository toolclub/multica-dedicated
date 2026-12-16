package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type validatedDeletionKey struct{}
type validatedDeletion struct {
	source string
	issues map[pgtype.UUID]bool
}

// WithValidatedIssueDeletion retains only this transaction's successful caller
// check when native cleanup subsequently cancels that caller's own task.
func WithValidatedIssueDeletion(ctx context.Context, issues []db.Issue) context.Context {
	source, _ := ctx.Value(taskSelectionKey{}).(string)
	ids := make(map[pgtype.UUID]bool, len(issues))
	for _, issue := range issues {
		ids[issue.ID] = true
	}
	return context.WithValue(ctx, validatedDeletionKey{}, validatedDeletion{source, ids})
}

func deletionCallerValidated(ctx context.Context, issue pgtype.UUID) bool {
	proof, ok := ctx.Value(validatedDeletionKey{}).(validatedDeletion)
	source, _ := ctx.Value(taskSelectionKey{}).(string)
	return ok && source != "" && proof.source == source && proof.issues[issue]
}

// GuardIssueDelete runs before cancellation and again under the deletion lock.
// A released node's own Issue may be removed only after it is done and all runs settle.
func GuardIssueDelete(ctx context.Context, q *db.Queries, issue db.Issue) error {
	if _, locked := ctx.Value(issueDeletionLocksKey{}).(map[pgtype.UUID]bool); !locked {
		relevant, err := q.SeeyonWorkflowIssueDeletionRelevant(ctx, db.SeeyonWorkflowIssueDeletionRelevantParams{WorkspaceID: issue.WorkspaceID, IssueIds: []pgtype.UUID{issue.ID}})
		if err != nil || !relevant {
			return err
		}
	}
	executions, err := q.SeeyonLockWorkflowExecutionsForParentIssue(ctx, db.SeeyonLockWorkflowExecutionsForParentIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil {
		return err
	}
	for _, execution := range executions {
		if execution.State != ExecutionCompleted {
			return Fail(409, "workflow_parent_execution_incomplete")
		}
		_, update, pending, err := pendingPlanUpdate(ctx, q, execution.WorkspaceID, execution.DocumentID)
		if err != nil {
			return err
		}
		if pending && len(update.Affected) > 0 {
			return Fail(409, "workflow_parent_execution_incomplete")
		}
	}
	n, managed, err := managedNode(ctx, q, issue)
	if err != nil {
		return err
	}
	if managed && n.IssueID == issue.ID {
		pending, err := q.SeeyonWorkflowPlanUpdateAffectsNode(ctx, db.SeeyonWorkflowPlanUpdateAffectsNodeParams{WorkspaceID: n.WorkspaceID, DocumentID: n.DocumentID, NodeID: n.NodeID})
		if err != nil {
			return err
		}
		if pending {
			return Fail(409, "workflow_managed_issue_delete_forbidden")
		}
	}
	if n.IssueID.Valid && issue.ID != n.IssueID {
		if source, ok := ctx.Value(taskSelectionKey{}).(string); ok && source != "" {
			if managed {
				err := managedRunMatches(ctx, q, n, uid(source))
				var failure *Failure
				if errors.As(err, &failure) && failure.ErrorCode == "workflow_run_not_bound" {
					doc, lookupErr := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: n.WorkspaceID, ID: n.DocumentID})
					if lookupErr != nil {
						return lookupErr
					}
					if deletionCallerValidated(ctx, issue.ID) || taskMayCoordinateExecution(ctx, q, uid(source), doc) {
						return nil
					}
				}
				return err
			}
			return guardBoundWorkflowRun(ctx, q, n, uid(source))
		}
		return nil
	}
	if n.IssueID == issue.ID && n.State == NodeReleased {
		facts, err := q.SeeyonWorkflowExecutionFacts(ctx, db.SeeyonWorkflowExecutionFactsParams{WorkspaceID: issue.WorkspaceID, IssueIds: []pgtype.UUID{issue.ID}, RequireStopReceipt: ldapauth.Only()})
		if err != nil {
			return err
		}
		if len(facts) != 1 || IssueBehavior(facts[0]) != "done" || unsettled(facts[0]) {
			return Fail(409, "workflow_released_issue_delete_requires_done")
		}
	}
	if source, ok := ctx.Value(taskSelectionKey{}).(string); ok && source != "" {
		docs, err := q.SeeyonFindWorkflowIssueContext(ctx, db.SeeyonFindWorkflowIssueContextParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
		if err != nil {
			return err
		}
		if n.DocumentID.Valid {
			doc, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: issue.WorkspaceID, ID: n.DocumentID})
			if err != nil {
				return err
			}
			docs = append(docs, doc)
		}
		for _, doc := range docs {
			if !deletionCallerValidated(ctx, issue.ID) && !taskMayCoordinateExecution(ctx, q, uid(source), doc) {
				return Fail(403, "workflow_task_context_required")
			}
		}
	}
	if managed && n.State != NodeAccepted {
		return Fail(409, "workflow_managed_issue_delete_forbidden")
	}
	return nil
}

// IssueDeleted is part of the native delete transaction, before tasks disappear.
func IssueDeleted(ctx context.Context, q *db.Queries, issue db.Issue) error {
	if _, ok := ctx.Value(issueDeletionLocksKey{}).(map[pgtype.UUID]bool); !ok {
		var err error
		ctx, err = LockIssueDeletionWorkflows(ctx, q, []db.Issue{issue})
		if err != nil {
			return err
		}
	}
	if len(ctx.Value(issueDeletionLocksKey{}).(map[pgtype.UUID]bool)) == 0 {
		groups, _ := ctx.Value(issueDeletionRelevanceKey{}).(map[pgtype.UUID][]pgtype.UUID)
		if _, relevant := groups[issue.WorkspaceID]; !relevant {
			return nil
		}
		if err := q.SeeyonDeleteWorkflowSnapshotsForIssue(ctx, db.SeeyonDeleteWorkflowSnapshotsForIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID}); err != nil {
			return err
		}
		return q.SeeyonDeleteWorkflowRunsForIssue(ctx, db.SeeyonDeleteWorkflowRunsForIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	}
	current, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: issue.WorkspaceID, ID: issue.ID})
	if err != nil {
		return err
	}
	issue = current
	locked := ctx.Value(issueDeletionLocksKey{}).(map[pgtype.UUID]bool)
	linked, _, err := lockManagedNode(ctx, q, issue)
	if err != nil {
		return err
	}
	if linked.DocumentID.Valid && !locked[linked.DocumentID] {
		return Fail(409, "workflow_binding_changed")
	}
	if err := GuardIssueDelete(ctx, q, issue); err != nil {
		return err
	}
	n, err := q.SeeyonGetWorkflowExecutionNodeForIssue(ctx, db.SeeyonGetWorkflowExecutionNodeForIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		if n.State == NodeReleased {
			n.AcceptedIssueRevision = issue.Revision
		}
		next, err := NextNode(n, Node{}, NodeEvent{Kind: NodeIssueDeleted})
		if err != nil {
			return err
		}
		if err := putNode(ctx, q, next); err != nil {
			return err
		}
	}
	ids := make([]pgtype.UUID, 0, len(locked))
	for id := range locked {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return str(ids[i]) < str(ids[j]) })
	for _, id := range ids {
		if err := unlinkDeletedIssue(ctx, q, issue.WorkspaceID, id, issue.ID); err != nil {
			return err
		}
	}
	if err := ParentIssueDeleted(ctx, q, issue.WorkspaceID, issue.ID); err != nil {
		return err
	}

	if err := q.SeeyonDeleteWorkflowSnapshotsForIssue(ctx, db.SeeyonDeleteWorkflowSnapshotsForIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID}); err != nil {
		return err
	}
	return q.SeeyonDeleteWorkflowRunsForIssue(ctx, db.SeeyonDeleteWorkflowRunsForIssueParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
}

// unlinkDeletedIssue changes only the deleted association. Draft edits and
// historical revisions remain independent of the applied revision repair.
func unlinkDeletedIssue(ctx context.Context, q *db.Queries, ws, document, issue pgtype.UUID) error {
	d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{WorkspaceID: ws, ID: document})
	if err != nil {
		return err
	}
	draft, err := DecodeGraph(d.Graph)
	if err != nil {
		return err
	}
	clear := func(g *Graph) bool {
		changed := false
		for i := range g.Nodes {
			if g.Nodes[i].IssueID == str(issue) {
				g.Nodes[i].IssueID = ""
				changed = true
			}
		}
		return changed
	}
	draftChanged := clear(&draft)
	activeChanged := false
	if d.ActiveRevision.Valid {
		rev, err := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
		if err != nil {
			return err
		}
		active, err := DecodeGraph(rev.Graph)
		if err != nil {
			return err
		}
		activeChanged = clear(&active)
		if activeChanged {
			raw, err := json.Marshal(active)
			if err != nil {
				return err
			}
			next := d.Version + 1
			if _, err := q.SeeyonCreateWorkflowRevision(ctx, db.SeeyonCreateWorkflowRevisionParams{DocumentID: d.ID, Revision: next, Name: rev.Name, Graph: raw, Text: Render(str(d.ID), rev.Name, next, active), Summary: "Deleted Issue association removed", CreatedBy: d.OwnerID}); err != nil {
				return err
			}
			d.ActiveRevision = pgtype.Int4{Int32: next, Valid: true}
		}
	}
	if !draftChanged && !activeChanged {
		return nil
	}
	if draftChanged {
		d.Graph, err = json.Marshal(draft)
		if err != nil {
			return err
		}
	}
	_, err = save(ctx, q, d)
	return err
}

func ChatDeleted(ctx context.Context, q *db.Queries, ws, chat pgtype.UUID) error {
	if err := q.SeeyonDeleteWorkflowPanelChat(ctx, db.SeeyonDeleteWorkflowPanelChatParams{WorkspaceID: ws, ChatSessionID: chat}); err != nil {
		return err
	}
	if err := q.SeeyonDeleteWorkflowRunTokensForChat(ctx, db.SeeyonDeleteWorkflowRunTokensForChatParams{WorkspaceID: ws, ChatSessionID: chat}); err != nil {
		return err
	}
	if err := q.SeeyonDeleteWorkflowSnapshotsForChat(ctx, db.SeeyonDeleteWorkflowSnapshotsForChatParams{WorkspaceID: ws, ChatSessionID: chat}); err != nil {
		return err
	}
	return q.SeeyonDeleteWorkflowRunsForChat(ctx, db.SeeyonDeleteWorkflowRunsForChatParams{WorkspaceID: ws, ChatSessionID: chat})
}

type issueDeletionLocksKey struct{}
type issueDeletionRelevanceKey struct{}

// LockIssueDeletionWorkflows follows confirmation's document/execution/node
// order. Callers hold all native Issue locks before entering this function.
func LockIssueDeletionWorkflows(ctx context.Context, q *db.Queries, issues []db.Issue) (context.Context, error) {
	documents := map[pgtype.UUID]pgtype.UUID{}
	groups := map[pgtype.UUID][]pgtype.UUID{}
	for _, issue := range issues {
		groups[issue.WorkspaceID] = append(groups[issue.WorkspaceID], issue.ID)
	}
	for ws, ids := range groups {
		relevant, err := q.SeeyonWorkflowIssueDeletionRelevant(ctx, db.SeeyonWorkflowIssueDeletionRelevantParams{WorkspaceID: ws, IssueIds: ids})
		if err != nil {
			return ctx, err
		}
		if !relevant {
			delete(groups, ws)
			continue
		}
		docs, err := q.SeeyonWorkflowDocumentsForIssueDeletion(ctx, db.SeeyonWorkflowDocumentsForIssueDeletionParams{WorkspaceID: ws, IssueIds: ids})
		if err != nil {
			return ctx, err
		}
		for _, doc := range docs {
			documents[doc.ID] = doc.WorkspaceID
		}
	}
	for _, issue := range issues {
		if _, relevant := groups[issue.WorkspaceID]; !relevant {
			continue
		}
		n, _, err := managedNode(ctx, q, issue)
		if err != nil {
			return ctx, err
		}
		if n.DocumentID.Valid {
			documents[n.DocumentID] = issue.WorkspaceID
		}
		docs, err := q.SeeyonFindWorkflowIssueContext(ctx, db.SeeyonFindWorkflowIssueContextParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
		if err != nil {
			return ctx, err
		}
		for _, d := range docs {
			documents[d.ID] = d.WorkspaceID
		}
	}
	ids := make([]pgtype.UUID, 0, len(documents))
	for id := range documents {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return str(ids[i]) < str(ids[j]) })
	for _, id := range ids {
		if _, err := q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{WorkspaceID: documents[id], ID: id}); err != nil {
			return ctx, err
		}
	}
	for _, id := range ids {
		if _, err := q.SeeyonLockWorkflowExecution(ctx, db.SeeyonLockWorkflowExecutionParams{WorkspaceID: documents[id], DocumentID: id}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return ctx, err
		}
	}
	for ws, issueIDs := range groups {
		latest, err := q.SeeyonWorkflowDocumentsForIssueDeletion(ctx, db.SeeyonWorkflowDocumentsForIssueDeletionParams{WorkspaceID: ws, IssueIds: issueIDs})
		if err != nil {
			return ctx, err
		}
		for _, doc := range latest {
			if _, ok := documents[doc.ID]; !ok {
				return ctx, Fail(409, "workflow_binding_changed")
			}
		}
	}
	locked := map[pgtype.UUID]bool{}
	for _, id := range ids {
		locked[id] = true
	}
	ctx = context.WithValue(ctx, issueDeletionRelevanceKey{}, groups)
	return context.WithValue(ctx, issueDeletionLocksKey{}, locked), nil
}
