package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ValidateIssueLinks keeps repair operations within the reference's parent.
// Drafts may omit planning fields, but an association must always be unambiguous.
func ValidateIssueLinks(ctx context.Context, q *db.Queries, ws, parent pgtype.UUID, g Graph) error {
	problems := []Problem{}
	seen := map[pgtype.UUID]bool{}
	for _, n := range g.Nodes {
		if n.IssueID == "" {
			continue
		}
		id := uid(n.IssueID)
		if !id.Valid {
			problems = append(problems, Problem{NodeID: n.ID, Field: "issue_id", Code: "issue_id_invalid", Message: "关联任务标识无效"})
			continue
		}
		if !parent.Valid {
			problems = append(problems, Problem{NodeID: n.ID, Field: "issue_id", Code: "parent_required", Message: "请先绑定父任务，再关联其子任务"})
			continue
		}
		issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: ws, ID: id})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return Fail(404, "workflow_issue_unavailable")
		}
		if issue.ParentIssueID != parent || id == parent {
			problems = append(problems, Problem{NodeID: n.ID, Field: "issue_id", Code: "issue_not_child", Message: "只能关联当前父任务的直接子任务"})
		}
		if seen[id] {
			problems = append(problems, Problem{NodeID: n.ID, Field: "issue_id", Code: "issue_duplicate", Message: "一个任务只能关联一个节点"})
		}
		seen[id] = true
	}
	if len(problems) > 0 {
		return &Failure{422, "workflow_invalid", problems}
	}
	return nil
}
