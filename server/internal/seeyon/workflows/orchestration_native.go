package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// NativeIssueCall delegates to existing handlers with their admission checks.
type NativeIssueCall func(context.Context, WorkflowOperation, string, string, any, string) (json.RawMessage, error)

// A blocker edit advances the Issue revision without changing the brief.
// Keep only digests so retries can distinguish it from a member's edits.
type startIssueSnapshot struct {
	Status          string `json:"status"`
	TitleHash       string `json:"title_hash,omitempty"`
	DescriptionHash string `json:"description_hash,omitempty"`
}

func snapshotStartIssue(issue db.Issue, preserveText bool) *startIssueSnapshot {
	s := &startIssueSnapshot{Status: issue.Status}
	if !preserveText {
		s.TitleHash = fmt.Sprintf("%x", sha256.Sum256([]byte(issue.Title)))
		s.DescriptionHash = fmt.Sprintf("%x", sha256.Sum256([]byte(issue.Description.String)))
	}
	return s
}

func workflowIssueDescription(op WorkflowOperation) string {
	if op.CompactIssueBrief {
		return renderCompactIssueBrief(op)
	}
	text := op.Node.Description
	if op.Node.Deliverable != "" {
		text += "\n\nDeliverable: " + op.Node.Deliverable
	}
	if op.Node.Acceptance != "" {
		text += "\n\nAcceptance: " + op.Node.Acceptance
	}
	if op.WorkflowDescription != "" {
		text += "\n\nWorkflow delivery notes:\n" + op.WorkflowDescription
	}
	if op.RequestContext != "" {
		text += "\n\nConfirmed request context:\n" + op.RequestContext
	}
	return text
}

// ExecuteWorkflowOperation adapts durable coordination to ordinary Issue APIs.
// Admission, invocation restrictions, variables and lease behavior stay there.
func ExecuteNativeIssueOperation(ctx context.Context, q *db.Queries, op WorkflowOperation, call NativeIssueCall) (WorkflowOperationResult, error) {
	result := WorkflowOperationResult{}
	if err := validateOperationDispatch(ctx, q, op); err != nil {
		return result, err
	}
	d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: op.DocumentID, WorkspaceID: op.WorkspaceID})
	if err != nil {
		return result, err
	}
	if op.Kind != OperationTakeover {
		if err := ValidateOrchestrationProject(ctx, q, op.WorkspaceID, d.ProjectID); err != nil {
			return result, err
		}
	}
	switch op.Kind {
	case OperationTakeover:
		issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: op.WorkspaceID, ID: op.IssueID})
		if err != nil {
			return result, err
		}
		result.IssueID = issue.ID
		if issue.AssigneeType.String == "member" && issue.AssigneeID == op.OriginatorID {
			return result, nil
		}
		_, err = call(ctx, op, http.MethodPatch, str(issue.ID), map[string]any{"assignee_type": "member", "assignee_id": str(op.OriginatorID), "suppress_run": true, "expected_revision": issue.Revision}, "update")
		return result, err

	case OperationReopenParent:
		if !d.IssueID.Valid {
			return result, Fail(409, "workflow_parent_required")
		}
		fact, err := parentState(ctx, q, d)
		if err != nil {
			return result, err
		}
		if fact.Missing {
			return result, Fail(409, "workflow_parent_missing")
		}
		parent := fact.Issue
		result.IssueID = parent.ID
		if fact.Category == "closed" {
			return result, Fail(409, "workflow_parent_closed")
		}
		if fact.Category != "done" {
			return result, nil
		}
		_, err = call(ctx, op, http.MethodPatch, str(parent.ID), map[string]any{"status": "todo", "suppress_run": true, "expected_revision": parent.Revision}, "update")
		return result, err
	case OperationCreateParent:
		if d.IssueID.Valid {
			result.IssueID = d.IssueID
			parent, err := q.GetIssue(ctx, d.IssueID)
			if err != nil {
				return result, err
			}
			if parent.Status == "backlog" {
				_, err = call(ctx, op, http.MethodPatch, str(parent.ID), map[string]any{"status": "todo", "suppress_run": true, "expected_revision": parent.Revision}, "update")
			}
			return result, err
		}
		coordinator, err := ResolveCoordinator(ctx, q, d)
		if err != nil {
			return result, err
		}

		revision, err := q.SeeyonGetWorkflowRevision(ctx, db.SeeyonGetWorkflowRevisionParams{DocumentID: d.ID, Revision: d.ActiveRevision.Int32})
		if err != nil {
			return result, err
		}
		g, err := DecodeGraph(revision.Graph)
		if err != nil {
			return result, err
		}
		body := map[string]any{"title": d.Name, "description": op.RequestContext + "\n\n" + Render(str(d.ID), d.Name, d.ActiveRevision.Int32, g), "status": "todo", "project_id": str(op.ProjectID), "assignee_type": coordinator.Type, "assignee_id": str(coordinator.ID), "workflow_reference_id": str(d.ID), "workflow_revision": d.ActiveRevision.Int32}
		raw, err := call(ctx, op, http.MethodPost, "", body, OperationCreate)
		if err != nil {
			return result, err
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &created); err != nil {
			return result, err
		}
		result.IssueID = uid(created.ID)
		// CaptureManagedIssue suppresses the initial assignment run atomically.
		return result, nil
	case OperationCreate:
		if op.IssueID.Valid {
			result.IssueID = op.IssueID
			return result, nil
		}
		if op.Node.Assignee == nil {
			return result, Fail(422, "workflow_assignee_required")
		}
		description := workflowIssueDescription(op)
		body := map[string]any{"title": op.Node.Title, "description": description, "status": "backlog", "parent_issue_id": str(op.ParentIssueID), "project_id": str(op.ProjectID), "assignee_type": op.Node.Assignee.Type, "assignee_id": op.Node.Assignee.ID, "workflow_node_id": op.NodeID}
		raw, err := call(ctx, op, http.MethodPost, "", body, OperationCreate)
		if err != nil {
			return result, err
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &created); err != nil {
			return result, err
		}
		result.IssueID = uid(created.ID)
		return result, nil
	case OperationStart:
		if !op.IssueID.Valid || op.Node.Assignee == nil {
			return result, Fail(409, "workflow_issue_required")
		}
		issue, err := q.GetIssue(ctx, op.IssueID)
		if err != nil {
			return result, err
		}
		result.IssueID = issue.ID
		node, err := q.SeeyonGetWorkflowExecutionNodeForIssue(ctx, db.SeeyonGetWorkflowExecutionNodeForIssueParams{WorkspaceID: op.WorkspaceID, IssueID: issue.ID})
		if err != nil {
			return result, err
		}
		if node.Round != op.Round || node.NodeID != op.NodeID {
			return result, Fail(409, "workflow_stale_round")
		}
		if node.RunID.Valid {
			result.RunID = node.RunID
			return result, nil
		}
		if node.DispatchedIssueRevision == 0 {
			status := issuestatus.Todo
			if op.Node.Assignee.Type == "member" || issuestatus.Effective(ctx, q, op.WorkspaceID, issue.Status) == issuestatus.InProgress {
				status = issuestatus.InProgress
			}
			current := snapshotStartIssue(issue, false)
			initial := op.StartIssue
			if initial == nil {
				// Older claims have no digests. Preserve text on a changed Issue.
				initial = current
				if issue.Revision != op.IssueRevision || node.Reason == manualReopenReason {
					initial = &startIssueSnapshot{Status: issuestatus.Backlog}
				}
			}
			// Re-read the revision for an unchanged step. The native write still
			// compares it under lock, so a later edit cannot slip through.
			revision := op.IssueRevision
			if initial.Status == current.Status || status == issue.Status {
				revision = issue.Revision
			}
			body := map[string]any{"status": status, "assignee_type": op.Node.Assignee.Type, "assignee_id": op.Node.Assignee.ID, "expected_revision": revision, "suppress_run": true, "parent_issue_id": str(op.ParentIssueID)}
			if initial.TitleHash == current.TitleHash {
				body["title"] = op.Node.Title
			}
			if initial.DescriptionHash == current.DescriptionHash {
				body["description"] = workflowIssueDescription(op)
			}
			if _, err := call(ctx, op, http.MethodPatch, str(issue.ID), body, "update"); err != nil {
				return result, err
			}
		}
		if op.Node.Assignee.Type == "member" {
			return result, nil
		}
		// Rerun is the native explicit enqueue path. Its durable round receipt
		// prevents a retry after a lost response from creating another run.
		raw, err := call(ctx, op, http.MethodPost, str(issue.ID), map[string]any{}, "rerun")
		if err != nil {
			return result, err
		}
		var started struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &started); err != nil {
			return result, err
		}
		result.RunID = uid(started.ID)
		return result, nil
	case OperationAccept:
		issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: op.IssueID, WorkspaceID: op.WorkspaceID})
		if err != nil {
			return result, err
		}
		result.IssueID = issue.ID
		if issuestatus.Effective(ctx, q, op.WorkspaceID, issue.Status) == "done" {
			return result, nil
		}
		_, err = call(ctx, op, http.MethodPatch, str(issue.ID), map[string]any{"status": "done", "expected_revision": op.IssueRevision, "suppress_run": true}, "update")
		var failure *Failure
		if errors.As(err, &failure) && failure.Status == 409 && failure.ErrorCode == "revision_conflict" {
			return result, Fail(409, "workflow_acceptance_stale")
		}
		return result, err
	default:
		return result, fmt.Errorf("unknown workflow operation %q", op.Kind)
	}
}

// This read avoids stale remote calls; native transaction guards and creation
// CAS checks remain the authoritative fence against a concurrent revocation.
func validateOperationDispatch(ctx context.Context, q *db.Queries, op WorkflowOperation) error {
	if op.NodeID != "" {
		n, err := q.SeeyonGetWorkflowExecutionNode(ctx, db.SeeyonGetWorkflowExecutionNodeParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID, NodeID: op.NodeID})
		if err != nil {
			return err
		}
		if op.DispatchEpoch < 1 || n.Round != op.Round || n.DispatchEpoch != op.DispatchEpoch {
			return Fail(409, "workflow_stale_dispatch")
		}
		return nil
	}
	e, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: op.WorkspaceID, DocumentID: op.DocumentID})
	if err != nil {
		return err
	}
	if op.Generation < 1 || e.Generation != op.Generation {
		return Fail(409, "workflow_stale_dispatch")
	}
	return nil
}
