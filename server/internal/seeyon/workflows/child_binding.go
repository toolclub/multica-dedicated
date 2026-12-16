package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// CaptureCreatedIssue keeps all reference decisions inside the feature module
// while using the Issue service's existing transaction. The result suppresses
// only the initial assignment run for a parent already coordinated by its chat.
func CaptureCreatedIssue(ctx context.Context, q *db.Queries, issue db.Issue, nodeID string, sourceTaskID pgtype.UUID) (bool, error) {
	coordinating, err := guardCreatedParentCoordinator(ctx, q, issue, sourceTaskID)
	if err != nil {
		return false, err
	}
	user := SelectionUser(ctx, issue.CreatorID)
	if !issue.ParentIssueID.Valid && !HasSelection(ctx) && sourceTaskID.Valid {
		if err := BindCreatedParentFromTask(ctx, q, issue.WorkspaceID, issue.ID, sourceTaskID, user); err != nil {
			return false, err
		}
	}
	_, managed := ctx.Value(managedOperationKey{}).(managedOperation)
	if !managed {
		if err := BindCreatedChild(ctx, q, issue.WorkspaceID, issue.ParentIssueID, issue.ID, issue.CreatorType, issue.AssigneeType, issue.AssigneeID, nodeID, user, sourceTaskID); err != nil {
			return false, err
		}
	}
	managedParent, err := CaptureManagedIssue(ctx, q, issue)
	if err != nil {
		return false, err
	}
	coordinating = coordinating || managedParent
	return coordinating, Capture(ctx, q, issue.WorkspaceID, user, pgtype.UUID{}, issue.ID, pgtype.UUID{})
}

// BindCreatedParentFromTask attaches a reference to the first parent Issue
// authored by the chat/quick-create task that carried it. The human does not
// need to select the same document again or ask Mika to bind it explicitly.
// A document already assigned to a parent is left alone.
func BindCreatedParentFromTask(ctx context.Context, q *db.Queries, ws, issueID, taskID, user pgtype.UUID) error {
	if !taskID.Valid {
		return nil
	}
	snap, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, taskID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if !snap.DocumentID.Valid || snap.WorkspaceID != ws {
		return nil
	}
	task, err := q.GetAgentTask(ctx, taskID)
	if err != nil {
		return err
	}
	if task.OriginatorUserID.Valid {
		user = task.OriginatorUserID
	} else if task.InitiatorUserID.Valid {
		user = task.InitiatorUserID
	} else {
		return Fail(403, "workflow_originator_required")
	}
	if task.ChatSessionID.Valid {
		chat, err := q.GetChatSession(ctx, task.ChatSessionID)
		if err != nil || chat.WorkspaceID != ws || chat.CreatorID != user {
			return Fail(403, "workflow_task_scope_mismatch")
		}
	}
	d, err := q.SeeyonLockWorkflow(ctx, db.SeeyonLockWorkflowParams{ID: snap.DocumentID, WorkspaceID: ws})
	if err != nil {
		return err
	}
	if d.Kind != "reference" || d.DeletedAt.Valid || d.OwnerID != user {
		return Fail(403, "workflow_task_scope_mismatch")
	}
	if d.ProjectRequired && !d.ProjectID.Valid {
		return Fail(422, "workflow_project_required")
	}
	if !d.ActiveRevision.Valid {
		return Fail(409, "workflow_draft_not_applied")
	}
	if d.IssueID.Valid {
		return nil
	}
	if err := enabled(ctx, q, ws); err != nil {
		var failure *Failure
		if !errors.As(err, &failure) || failure.ErrorCode != "workflow_disabled" {
			return err
		}
		if err := allowDisabledParentBinding(ctx, q, d, user, issueID); err != nil {
			return err
		}
	}
	if err := bindProject(ctx, q, &d, issueID); err != nil {
		return err
	}
	d.IssueID = issueID
	_, err = save(ctx, q, d)
	return err
}

// BindCreatedChild runs in the same transaction that inserted child. A workflow
// node is a reference to an Issue, never an executor of it. This hook makes
// the link deterministic while leaving dispatch with the ordinary Issue flow.
func BindCreatedChild(ctx context.Context, q *db.Queries, ws, parentID, childID pgtype.UUID, creatorType string, assigneeType pgtype.Text, assigneeID pgtype.UUID, nodeID string, user, sourceTaskID pgtype.UUID) error {
	if !parentID.Valid {
		if nodeID != "" {
			return Fail(422, "workflow_parent_required")
		}
		return nil
	}
	on, err := q.SeeyonWorkflowEnabled(ctx, ws)
	if err != nil {
		return err
	}
	if !on && strings.TrimSpace(nodeID) == "" {
		return nil
	}
	docs, err := q.SeeyonLockWorkflowForIssue(ctx, db.SeeyonLockWorkflowForIssueParams{WorkspaceID: ws, IssueID: parentID})
	if err != nil {
		return err
	}
	if len(docs) == 0 {
		if nodeID != "" {
			return Fail(404, "workflow_parent_not_found")
		}
		return nil
	}
	if len(docs) != 1 {
		return Fail(409, "workflow_parent_ambiguous")
	}
	// Humans may add a supporting child outside the plan. Mika must first add
	// a node, so its Issue creation cannot silently omit the visible mapping.
	if strings.TrimSpace(nodeID) == "" && creatorType != "agent" {
		return nil
	}
	if strings.TrimSpace(nodeID) == "" {
		return Fail(422, "workflow_node_required")
	}
	if creatorType == "agent" {
		if !sourceTaskID.Valid {
			return Fail(403, "workflow_task_scope_mismatch")
		}
		task, err := q.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{ID: sourceTaskID, WorkspaceID: ws})
		if err != nil {
			return Fail(403, "workflow_task_scope_mismatch")
		}
		if task.OriginatorUserID.Valid {
			user = task.OriginatorUserID
		} else if task.InitiatorUserID.Valid {
			user = task.InitiatorUserID
		} else {
			return Fail(403, "workflow_originator_required")
		}
	}
	d := docs[0]
	if d.ProjectRequired && !d.ProjectID.Valid {
		return Fail(422, "workflow_project_required")
	}
	if !d.ActiveRevision.Valid {
		return Fail(409, "workflow_draft_not_applied")
	}
	rev, err := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
	if err != nil {
		return err
	}
	draft, err := DecodeGraph(d.Graph)
	if err != nil {
		return err
	}
	graph, err := DecodeGraph(rev.Graph)
	if err != nil {
		return err
	}
	if !user.Valid {
		return Fail(403, "workflow_originator_required")
	}
	index := -1
	for i, node := range graph.Nodes {
		if node.ID == nodeID {
			index = i
			break
		}
	}
	if index < 0 {
		return Fail(422, "workflow_node_not_found")
	}
	node := graph.Nodes[index]
	if node.IssueID == str(childID) {
		return nil
	}
	if !on {
		return Fail(403, "workflow_disabled")
	}
	if err := ValidateAccess(ctx, q, ws, user, graph); err != nil {
		return err
	}
	if node.IssueID != "" {
		return Fail(409, "workflow_node_already_linked")
	}
	if node.Assignee == nil || !assigneeType.Valid || !assigneeID.Valid || node.Assignee.Type != assigneeType.String || uid(node.Assignee.ID) != assigneeID {
		return Fail(422, "workflow_assignee_mismatch")
	}
	// Dispatch follows the applied plan. Merge only the automatic link into the
	// draft; never publish pending edits, resurrect removed nodes, or overwrite
	// an explicit association repair.
	for i := range draft.Nodes {
		if draft.Nodes[i].ID == nodeID && draft.Nodes[i].IssueID == node.IssueID {
			draft.Nodes[i].IssueID = str(childID)
		}
	}
	graph.Nodes[index].IssueID = str(childID)
	if err := ValidateIssueLinks(ctx, q, ws, parentID, graph); err != nil {
		return err
	}
	graphJSON, err := json.Marshal(graph)
	if err != nil {
		return err
	}
	nextRevision := d.Version + 1
	if _, err := q.SeeyonCreateWorkflowRevision(ctx, db.SeeyonCreateWorkflowRevisionParams{
		DocumentID: d.ID, Revision: nextRevision, Name: rev.Name, Graph: graphJSON,
		Text:    Render(str(d.ID), rev.Name, nextRevision, graph),
		Summary: "Child Issue linked to node " + nodeID, CreatedBy: user,
	}); err != nil {
		return err
	}
	d.Graph, err = json.Marshal(draft)
	if err != nil {
		return err
	}
	d.ActiveRevision = pgtype.Int4{Int32: nextRevision, Valid: true}
	_, err = save(ctx, q, d)
	return err
}
