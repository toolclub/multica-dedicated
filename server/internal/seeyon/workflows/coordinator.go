package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ParentCoordinator resolves the assignee before the ordinary assignment and
// credential-sharing gates. It never changes existing Issues or dispatches work.
func ParentCoordinator(ctx context.Context, q *db.Queries, ws, parent, sourceTask, creator pgtype.UUID, requestedType pgtype.Text, requestedID pgtype.UUID) (pgtype.Text, pgtype.UUID, error) {
	unchanged := func(err error) (pgtype.Text, pgtype.UUID, error) { return requestedType, requestedID, err }
	if parent.Valid || !sourceTask.Valid {
		return unchanged(nil)
	}
	snap, err := q.SeeyonGetWorkflowTaskSnapshot(ctx, sourceTask)
	if errors.Is(err, pgx.ErrNoRows) {
		return unchanged(nil)
	}
	if err != nil {
		return unchanged(err)
	}
	if !snap.DocumentID.Valid || snap.WorkspaceID != ws {
		return unchanged(nil)
	}
	task, err := q.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{ID: sourceTask, WorkspaceID: ws})
	if err != nil {
		return unchanged(err)
	}
	if !task.AgentID.Valid || task.AgentID != creator {
		return unchanged(Fail(403, "workflow_task_scope_mismatch"))
	}
	d, err := q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: snap.DocumentID, WorkspaceID: ws})
	if err != nil {
		return unchanged(err)
	}
	if d.IssueID.Valid {
		return unchanged(nil)
	}
	user := task.OriginatorUserID
	if !user.Valid {
		user = task.InitiatorUserID
	}
	if !user.Valid {
		return unchanged(Fail(403, "workflow_originator_required"))
	}
	if d.Kind != "reference" || d.DeletedAt.Valid || d.OwnerID != user {
		return unchanged(Fail(403, "workflow_task_scope_mismatch"))
	}
	if requestedType.Valid || requestedID.Valid {
		if !requestedType.Valid || requestedType.String != "agent" || requestedID != task.AgentID {
			return unchanged(Fail(422, "workflow_coordinator_mismatch"))
		}
	}
	return pgtype.Text{String: "agent", Valid: true}, task.AgentID, nil
}

// guardCreatedParentCoordinator catches service callers and races in the same
// transaction as reference binding. Admission must already have seen this actor.
func guardCreatedParentCoordinator(ctx context.Context, q *db.Queries, issue db.Issue, sourceTask pgtype.UUID) (bool, error) {
	if issue.CreatorType != "agent" {
		return false, nil
	}
	kind, id, err := ParentCoordinator(ctx, q, issue.WorkspaceID, issue.ParentIssueID, sourceTask, issue.CreatorID, pgtype.Text{}, pgtype.UUID{})
	if err != nil {
		return false, err
	}
	if !kind.Valid {
		return false, nil
	}
	if kind != issue.AssigneeType || id != issue.AssigneeID {
		return false, Fail(422, "workflow_coordinator_required")
	}
	return true, nil
}

// Coordinator is the recipient of coordination work, independent of the task's
// runtime owner. Human parents receive inbox notices instead of agent wakeups.
type Coordinator struct {
	Type string
	ID   pgtype.UUID
}

func ResolveCoordinator(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument) (Coordinator, error) {
	if d.IssueID.Valid {
		parent, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: d.WorkspaceID, ID: d.IssueID})
		if err != nil {
			return Coordinator{}, err
		}
		if parent.AssigneeID.Valid {
			if parent.AssigneeType.String == "agent" || parent.AssigneeType.String == "member" {
				return Coordinator{Type: parent.AssigneeType.String, ID: parent.AssigneeID}, nil
			}
			if parent.AssigneeType.String == "squad" {
				squad, err := q.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{WorkspaceID: d.WorkspaceID, ID: parent.AssigneeID})
				if err != nil {
					return Coordinator{}, err
				}
				if squad.LeaderID.Valid {
					return Coordinator{Type: "agent", ID: squad.LeaderID}, nil
				}
			}
		}
		return Coordinator{Type: "member", ID: d.OwnerID}, nil
	}
	if d.ChatSessionID.Valid {
		chat, err := q.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{WorkspaceID: d.WorkspaceID, ID: d.ChatSessionID})
		if err != nil {
			return Coordinator{}, err
		}
		if chat.AgentID.Valid {
			return Coordinator{Type: "agent", ID: chat.AgentID}, nil
		}
		return Coordinator{}, Fail(409, "workflow_coordinator_required")
	}
	agent, err := q.GetAgentBySystemKey(ctx, db.GetAgentBySystemKeyParams{WorkspaceID: d.WorkspaceID, SystemKey: pgtype.Text{String: "mika", Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) {
		return Coordinator{}, Fail(409, "workflow_coordinator_required")
	}
	if err != nil {
		return Coordinator{}, err
	}
	return Coordinator{Type: "agent", ID: agent.ID}, nil
}
