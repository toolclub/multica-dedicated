package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func managedWakeupFixture(t *testing.T, squad bool) (workflows.WorkflowOperation, db.Agent) {
	t.Helper()
	op := setupManagedReview(t)
	ctx := context.Background()
	parent, err := testHandler.Queries.GetIssue(ctx, op.ParentIssueID)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := testHandler.Queries.GetAgent(ctx, parent.AssigneeID)
	if err != nil {
		t.Fatal(err)
	}
	assignment := &workflows.Assignee{Type: "agent", ID: uuidToString(agent.ID)}
	if squad {
		assignment = &workflows.Assignee{Type: "squad", ID: dbfx.Squad(t, "Workflow wakeup squad", uuidToString(agent.ID))}
	}
	op.Node.Assignee = assignment
	g := workflows.Graph{Nodes: []workflows.Node{op.Node}, Edges: []workflows.Edge{}}
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE issue SET assignee_type=$2,assignee_id=$3 WHERE id=$1", op.IssueID, assignment.Type, assignment.ID)
	dbfx.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", op.DocumentID, raw)
	dbfx.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1", op.DocumentID, raw)
	dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", op.DocumentID, raw, workflows.SemanticPlanHash(op.ProjectID, g))
	t.Cleanup(func() { cleanupChildDoneIssue(uuidToString(op.IssueID)) })
	return op, agent
}

func triggerManagedWakeup(t *testing.T, op workflows.WorkflowOperation, agent db.Agent, kind string) db.IssueWakeup {
	t.Helper()
	ctx := context.Background()
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	if kind == "custom" {
		w, err := svc.Create(ctx, op.IssueID, parseUUID(testUserID), pgtype.UUID{}, service.WakeupInput{AgentID: uuidToString(agent.ID), Instruction: "Continue reviewing the current delivery", Kind: "at", AfterSeconds: 60})
		if err != nil {
			t.Fatal(err)
		}
		dbfx.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 second' WHERE id=$1", w.ID)
		if err := svc.TickWorkspaces(ctx, op.WorkspaceID); err != nil {
			t.Fatal(err)
		}
		return w
	}
	child := dbfx.Issue(t, "Delegated review detail", testutil.Cols{"parent_issue_id": uuidToString(op.IssueID), "project_id": uuidToString(op.ProjectID), "assignee_type": "member", "assignee_id": testUserID, "status": "in_progress"})
	t.Cleanup(func() { cleanupChildDoneIssue(child) })
	if err := svc.ProcessChildEvents(ctx, op.IssueID); err != nil {
		t.Fatal(err)
	}
	if kind == "late_child_done" {
		// Deliver a captured child-close fact after acceptance, without asking
		// the Issue API to authorize a new write to already accepted work.
		dbfx.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", child)
		if err := svc.ProcessChildEvents(ctx, op.IssueID); err != nil {
			t.Fatal(err)
		}
	} else {
		updateChildStatus(t, child, "done")
	}
	w, err := testHandler.Queries.GetSystemWakeup(ctx, db.GetSystemWakeupParams{IssueID: op.IssueID, SystemRule: pgtype.Text{String: service.SystemRuleChildDone, Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestManagedWorkflowWakeupSuppressesTerminalWithoutDisablingLaterRounds(t *testing.T) {
	for _, kind := range []string{"child_done", "custom"} {
		for _, state := range []string{workflows.NodeAccepted, workflows.NodeReleased, workflows.NodeRetired, workflows.ExecutionCompleted, "deferred"} {
			t.Run(kind+"/"+state, func(t *testing.T) {
				op, agent := managedWakeupFixture(t, true)
				ctx := context.Background()
				q := testHandler.Queries
				svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
				var rule db.IssueWakeup
				if kind == "custom" {
					var err error
					rule, err = svc.Create(ctx, op.IssueID, parseUUID(testUserID), pgtype.UUID{}, service.WakeupInput{AgentID: uuidToString(agent.ID), Instruction: "Review this current assignment", Kind: "event", Mode: "continuous", EventTypes: []string{"comment.created"}})
					if err != nil {
						t.Fatal(err)
					}
				}
				if state == workflows.ExecutionCompleted {
					dbfx.Exec(t, "UPDATE seeyon_workflow_execution SET state='completed' WHERE document_id=$1", op.DocumentID)
				} else if state == "deferred" {
					dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='review',status_disposition='deferred' WHERE document_id=$1", op.DocumentID)
				} else {
					dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state=$2 WHERE document_id=$1", op.DocumentID, state)
				}
				if kind == "custom" {
					if err := svc.Trigger(ctx, op.IssueID, rule.ID, parseUUID(testUserID)); err != nil {
						t.Fatal(err)
					}
				} else {
					trigger := kind
					if state == workflows.NodeAccepted {
						trigger = "late_child_done"
					}
					rule = triggerManagedWakeup(t, op, agent, trigger)
				}
				if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", uuidToString(rule.ID)); got != 0 {
					t.Fatalf("terminal wakeup created %d runs", got)
				}
				current, err := q.GetIssueWakeup(ctx, db.GetIssueWakeupParams{WorkspaceID: op.WorkspaceID, ID: rule.ID})
				if err != nil {
					t.Fatal(err)
				}
				if !current.Enabled || current.DisabledAt.Valid || current.PausedReason.Valid || !current.LastError.Valid {
					t.Fatalf("suppression lost visible reason or disabled future rounds: %+v", current)
				}
				if pending := dbfx.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", rule.ID); pending != 0 {
					t.Fatalf("terminal firing retained %d retry receipts", pending)
				}
				for i := 0; i < 3; i++ {
					if err := svc.TickWorkspaces(ctx, op.WorkspaceID); err != nil {
						t.Fatal(err)
					}
				}
				if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", uuidToString(rule.ID)); got != 0 {
					t.Fatalf("terminal sweeps created %d runs", got)
				}
				if state != workflows.NodeAccepted {
					return
				}
				// Accepted work can be explicitly reworked; the old rule must not
				// need an artificial enable to follow that new authorized round.
				o := &workflows.Orchestrator{Q: q, TX: testPool}
				status, err := o.Status(ctx, op.WorkspaceID, op.DocumentID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = o.Rework(ctx, op.WorkspaceID, op.DocumentID, parseUUID(testUserID), status.Version, op.NodeID, "New review round"); err != nil {
					t.Fatal(err)
				}
				dbfx.Exec(t, "UPDATE seeyon_workflow_node SET state='review' WHERE document_id=$1", op.DocumentID)
				if kind == "custom" {
					if err := svc.Trigger(ctx, op.IssueID, rule.ID, parseUUID(testUserID)); err != nil {
						t.Fatal(err)
					}
				} else {
					triggerManagedWakeup(t, op, agent, kind)
				}
				task, err := q.FindPendingWakeupTask(ctx, uuidToString(rule.ID))
				if err != nil {
					t.Fatal("new round did not reuse native rule", err)
				}
				bound, err := q.SeeyonGetWorkflowRun(ctx, task.ID)
				if err != nil || bound.Round != 2 || bound.DispatchEpoch != 2 {
					t.Fatalf("new wake adopted old scope: %+v / %v", bound, err)
				}
				if err := workflows.GuardManagedTaskClaim(ctx, q, task); err != nil {
					t.Fatal("new round wakeup cannot be claimed", err)
				}
			})
		}
	}
}

func TestManagedWorkflowCustomWakeupRunsObserverWithoutOwningDelivery(t *testing.T) {
	op, owner := managedWakeupFixture(t, false)
	observer := dbfx.Agent(t, "Unassigned observer", uuidToString(owner.RuntimeID))
	q := testHandler.Queries
	ctx := context.Background()
	agent, err := q.GetAgent(ctx, parseUUID(observer))
	if err != nil {
		t.Fatal(err)
	}
	before, err := q.GetIssue(ctx, op.IssueID)
	if err != nil {
		t.Fatal(err)
	}
	rule := triggerManagedWakeup(t, op, agent, "custom")
	task, err := q.FindPendingWakeupTask(ctx, uuidToString(rule.ID))
	if err != nil {
		t.Fatalf("authorized background observer was not dispatched: %v", err)
	}
	binding, err := q.SeeyonGetWorkflowRun(ctx, task.ID)
	if err != nil || !binding.Supplemental || binding.NodeID != op.NodeID || binding.Round != op.Round {
		t.Fatalf("observer changed delivery ownership: %+v %v", binding, err)
	}
	if err := workflows.GuardManagedTaskClaim(ctx, q, task); err != nil {
		t.Fatal(err)
	}
	after, err := q.GetIssue(ctx, op.IssueID)
	if err != nil || after.Status != before.Status || after.AssigneeID != before.AssigneeID || after.Revision != before.Revision {
		t.Fatalf("observer changed planned Issue: %+v %v", after, err)
	}
}

func TestManagedWorkflowNativeWakeupIsBoundBeforeClaim(t *testing.T) {
	for _, kind := range []string{"child_done", "custom"} {
		for _, squad := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/squad=%t", kind, squad), func(t *testing.T) {
				op, agent := managedWakeupFixture(t, squad)
				w := triggerManagedWakeup(t, op, agent, kind)
				ctx := context.Background()
				task, err := testHandler.Queries.FindPendingWakeupTask(ctx, uuidToString(w.ID))
				if err != nil {
					t.Fatal("native wakeup did not queue", err)
				}
				run, err := testHandler.Queries.SeeyonGetWorkflowRun(ctx, task.ID)
				if err != nil || run.DocumentID != op.DocumentID || run.NodeID != op.NodeID || run.Round != op.Round || run.DispatchEpoch != op.DispatchEpoch {
					t.Fatalf("wakeup missing current round binding: %+v / %v", run, err)
				}
				if task.IsLeaderTask != squad || task.SquadID.Valid != squad {
					t.Fatalf("native squad authority changed: %+v", task.IsLeaderTask)
				}
				claimed, err := testHandler.TaskService.ClaimTask(ctx, agent.ID)
				if err != nil || claimed == nil || claimed.ID != task.ID {
					t.Fatalf("native claim failed: %+v / %v", claimed, err)
				}
				runtime, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
				if err != nil {
					t.Fatal(err)
				}
				req := newOwnerDaemonRequest(http.MethodPost, "/claim", nil)
				_, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, claimed, runtime, uuidToString(task.RuntimeID), testWorkspaceID)
				if failure != nil {
					t.Fatalf("daemon delivery rejected bound wakeup: %+v", failure)
				}
			})
		}
	}
}
