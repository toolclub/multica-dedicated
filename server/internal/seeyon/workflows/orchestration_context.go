package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	managedCoordinatorCapability = workflowcontext.ManagedCoordinatorCapability
	managedWorkerCapability      = workflowcontext.ManagedWorkerCapability
	managedRecoveryCapability    = workflowcontext.ManagedRecoveryCapability
)

// A planned node run owns its delivery even when the same agent coordinates
// the plan. Supplemental discussions, including @Mika, retain their own role.
func taskCoordinatesWorkflow(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, taskID pgtype.UUID) (bool, error) {
	run, err := q.SeeyonGetWorkflowRun(ctx, taskID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if err == nil && run.WorkspaceID == d.WorkspaceID && run.DocumentID == d.ID && !run.Supplemental {
		return false, nil
	}
	return taskHasCoordinatorIdentity(ctx, q, d, taskID)
}

// Status commands use the coordinator's identity independently of the role
// presented to a particular run. Participation and epoch checks still apply.
func taskHasCoordinatorIdentity(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, taskID pgtype.UUID) (bool, error) {
	task, err := q.GetAgentTask(ctx, taskID)
	if err != nil {
		return false, err
	}
	if d.IssueID.Valid && task.IssueID == d.IssueID {
		return true, nil
	}
	if d.ChatSessionID.Valid {
		chat, err := q.GetChatSession(ctx, d.ChatSessionID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		if err == nil && (task.ChatSessionID == chat.ID || task.AgentID == chat.AgentID) {
			return true, nil
		}
	}
	coordinator, err := ResolveCoordinator(ctx, q, d)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		var failure *Failure
		if !errors.As(err, &failure) {
			return false, err
		}
	}
	if err == nil && coordinator.Type == "agent" && coordinator.ID == task.AgentID {
		return true, nil
	}
	agent, err := q.GetAgent(ctx, task.AgentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return agent.SystemKey.Valid && agent.SystemKey.String == "mika", nil
}

const panelInstruction = "Workflow editor: use the selected step or connection in this running instance. Preserve its existing IDs and links. Edit and apply this reference in place, never its template.\n"

func panelContext(task db.AgentTaskQueue, d db.SeeyonWorkflowDocument) string {
	if task.ChatSessionID.Valid && d.IssueID.Valid && task.ChatSessionID != d.ChatSessionID {
		return panelInstruction
	}
	return ""
}

func managedTaskContext(ctx context.Context, q *db.Queries, d db.SeeyonWorkflowDocument, task db.AgentTaskQueue, snapshot db.SeeyonWorkflowTaskSnapshot, canEdit bool, facts string) (string, bool, error) {
	execution, err := q.SeeyonGetWorkflowExecution(ctx, db.SeeyonGetWorkflowExecutionParams{WorkspaceID: d.WorkspaceID, DocumentID: d.ID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", false, err
	}
	if !d.OrchestrationRequired && errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	capability := workerCapability
	role := "worker"
	if canEdit {
		capability = managedWorkerCapability
		coordinator, err := taskCoordinatesWorkflow(ctx, q, d, snapshot.TaskID)
		if err != nil {
			return "", false, err
		}
		if coordinator {
			capability = managedCoordinatorCapability
			role = "coordinator"
		}
	}
	status, err := (&Orchestrator{Q: q}).status(ctx, d.WorkspaceID, d.ID, false)
	if err != nil {
		return "", false, err
	}
	var handoff string
	if execution.DocumentID.Valid {
		binding, err := q.SeeyonGetWorkflowRun(ctx, snapshot.TaskID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", false, err
		}
		if err == nil && binding.DocumentID == d.ID && binding.WorkspaceID == d.WorkspaceID {
			handoff, err = deliveryBrief(ctx, q, task, binding, d, execution, &status)
			if err != nil {
				return "", false, err
			}
			if !compactIssueBriefEnabled(execution.Graph) {
				base, _ := splitWorkflowReworkContext(execution.RequestContext)
				currentNotes := strings.TrimPrefix(dispatchWorkflowRequestContext(execution.RequestContext, binding.NodeID, binding.Round), base)
				if currentNotes != "" {
					facts += "\n<workflow_current_rework>\n" + currentNotes + "\n</workflow_current_rework>\n"
				}
			}
		}
	}
	if status.AuthorizationRequired || len(status.WaitingRuns) > 0 {
		capability += managedRecoveryCapability
	}
	linked := Graph{}
	for _, node := range status.Nodes {
		linked.Nodes = append(linked.Nodes, Node{IssueID: node.IssueID})
	}
	discussion, err := recentWorkflowDiscussion(ctx, q, d, linked)
	if err != nil {
		return "", false, err
	}
	raw, err := json.Marshal(status)
	if err != nil {
		return "", false, err
	}
	return handoff + snapshot.Text + "\n<workflow_platform_rules role=\"" + role + "\">\n" + panelContext(task, d) + capability + projectCapability + "\n</workflow_platform_rules>\n" + facts + discussion + "\n<workflow_coordination_observation>\n" + string(raw) + "\n</workflow_coordination_observation>\n", true, nil
}
