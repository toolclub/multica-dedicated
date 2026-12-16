package workflows

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// IssueBehavior follows the platform projection; custom nonterminal keys retain
// their identity and never acquire built-in review semantics from a category.
func IssueBehavior(f db.SeeyonWorkflowExecutionFactsRow) string {
	if f.EffectiveStatus != "" {
		return f.EffectiveStatus
	}
	if f.Category == "done" {
		return "done"
	}
	if f.Category == "closed" {
		return "cancelled"
	}
	return f.Status
}
func assigneeMatches(def Node, f db.SeeyonWorkflowExecutionFactsRow) bool {
	return def.Assignee != nil && f.AssigneeType.String == def.Assignee.Type && str(f.AssigneeID) == def.Assignee.ID
}
func unsettled(f db.SeeyonWorkflowExecutionFactsRow) bool { return f.UnsettledRuns > 0 }
func dependencyReady(g Graph, nodes []db.SeeyonWorkflowNode, facts []db.SeeyonWorkflowExecutionFactsRow, id string) (bool, string) {
	return DependencyReadiness(g, dependencyProjection(g, nodes, facts), id)
}
func nodeAllowedActions(state string, planChanged bool) []string {
	actions := []string{}
	if planChanged {
		return actions
	}
	switch state {
	case NodeReview:
		actions = append(actions, "accept", "rework")
	case NodeAccepted:
		actions = append(actions, "rework")
	case NodeBlocked:
		actions = append(actions, "rework", "takeover", "retry")
	case NodeRunning:
		actions = append(actions, "rework")
	case NodeWaiting, NodeReady:
		actions = append(actions, "takeover", "rework")
	}
	return actions
}

func dependencyProjection(g Graph, nodes []db.SeeyonWorkflowNode, facts []db.SeeyonWorkflowExecutionFactsRow) []db.SeeyonWorkflowNode {
	p := append([]db.SeeyonWorkflowNode(nil), nodes...)
	var completed []int
	for i, n := range p {
		if n.State == NodeReleased {
			if n.Reason == manualReviewRequired && n.IssueID.Valid {
				continue
			}
			if !n.IssueID.Valid && n.AcceptedIssueRevision > 0 {
				p[i].State = NodeAccepted
				completed = append(completed, i)
				continue
			}
			for _, f := range facts {
				if n.IssueID == f.ID && IssueBehavior(f) == "done" && !unsettled(f) {
					p[i].State = NodeAccepted
					completed = append(completed, i)
				}
			}
		}
	}
	// A manual task may finish while its own inputs are being redone.
	// Its result cannot open a downstream branch ahead of those inputs.
	if len(completed) > 0 {
		index := indexDependencies(g, p)
		for _, i := range completed {
			for id := range index.requiredPredecessors(p[i].NodeID) {
				if predecessor := index.nodes[id]; predecessor == nil || predecessor.State != NodeAccepted {
					p[i].State = NodeReleased
					break
				}
			}
		}
	}
	return p
}

func indexDependenciesWithFacts(g Graph, nodes []db.SeeyonWorkflowNode, facts []db.SeeyonWorkflowExecutionFactsRow) *dependencyIndex {
	index := indexDependencies(g, nodes)
	projected := dependencyProjection(g, nodes, facts)
	for i, n := range nodes {
		if n.State == NodeReleased {
			index.nodes[n.NodeID] = &projected[i]
		}
	}
	return index
}

func allNodesAccepted(g Graph, nodes []db.SeeyonWorkflowNode, facts []db.SeeyonWorkflowExecutionFactsRow) bool {
	if len(g.Nodes) == 0 {
		return false
	}
	byID := map[string]db.SeeyonWorkflowNode{}
	for _, n := range dependencyProjection(g, nodes, facts) {
		byID[n.NodeID] = n
	}
	for _, def := range g.Nodes {
		n, ok := byID[def.ID]
		if !ok || n.State != NodeAccepted {
			return false
		}
	}
	return true
}

type parentFact struct {
	Issue    db.Issue
	Category string
	Missing  bool
}

func parentState(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument) (parentFact, error) {
	if !d.IssueID.Valid {
		return parentFact{Missing: true}, nil
	}
	issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: d.WorkspaceID, ID: d.IssueID})
	if errors.Is(err, pgx.ErrNoRows) {
		return parentFact{Missing: true}, nil
	}
	if err != nil {
		return parentFact{}, err
	}
	category, err := issuestatus.CategoryWithError(ctx, q, d.WorkspaceID, issue.Status)
	return parentFact{Issue: issue, Category: category}, err
}

func terminalNodeState(state string) bool {
	return state == NodeAccepted || state == NodeRetired || state == NodeReleased
}
