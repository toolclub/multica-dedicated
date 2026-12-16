package workflows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Never name an intermediate issue: the caller may not see its project.
var ErrBlockerCycle = errors.New("This would create a cycle with workflow dependencies. Remove the conflicting blocker or use a rework edge.")

// CheckIssueBlockers validates both directions of a changed stage. A pure
// removal must remain possible even when repairing a pre-existing cycle.
func CheckIssueBlockers(ctx context.Context, q *db.Queries, before, after db.Issue, added bool) error {
	moved := before.Stage != after.Stage || before.ParentIssueID != after.ParentIssueID
	if !added && !moved {
		return nil
	}
	return checkBlockerCycle(ctx, q, db.SeeyonWorkflowBlockerCycleParams{
		WorkspaceID: after.WorkspaceID, IssueIds: []pgtype.UUID{after.ID}, StageChanged: moved,
	})
}

func checkBlockerCycle(ctx context.Context, q *db.Queries, params db.SeeyonWorkflowBlockerCycleParams) error {
	if err := q.SeeyonLockWorkflowDependencies(ctx, params.WorkspaceID); err != nil {
		return err
	}
	cyclic, err := q.SeeyonWorkflowBlockerCycle(ctx, params)
	if err != nil {
		return err
	}
	if cyclic {
		return ErrBlockerCycle
	}
	return nil
}

// Check the target plan before any stop is requested. Include existing
// children bound by this revision even if they have no execution row yet.
func checkPlanBlockers(ctx context.Context, q *db.Queries, ws, doc pgtype.UUID, g Graph, nodes []db.SeeyonWorkflowNode) error {
	linked := make(map[string]pgtype.UUID, len(nodes))
	for _, n := range nodes {
		if n.IssueID.Valid && n.State != NodeRetired {
			linked[n.NodeID] = n.IssueID
		}
	}
	var ids []pgtype.UUID
	for _, n := range g.Nodes {
		id := linked[n.ID]
		if !id.Valid {
			id = uid(n.IssueID)
		}
		if id.Valid {
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		return nil
	}
	err := checkBlockerCycle(ctx, q, db.SeeyonWorkflowBlockerCycleParams{WorkspaceID: ws, ApplyingDocument: doc, IssueIds: ids})
	if errors.Is(err, ErrBlockerCycle) {
		return &Failure{422, "workflow_invalid", []Problem{{Code: "dependency_cycle", Field: "edges", Message: "任务阻塞和流程前置依赖形成循环。请移除冲突的阻塞关系，或将返工关系改为返工线。"}}}
	}
	return err
}
