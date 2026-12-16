// A policy-denied dispatch must record WHY the rule was disabled, and a manual
// disable must keep its empty marker so a later policy switch cannot revive it
// (WK-1/WK-2/WK-4, AC1). by AI.Coding
package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// policyWakeupFixture builds the shared-agent shape the policy actually gates:
// the rule lives in the receiving workspace and targets a published agent.
type policyWakeupFixture struct {
	pool        *pgxpool.Pool
	q           *db.Queries
	svc         *IssueWakeupService
	publisherWS string
	receiverWS  string
	ownerID     string
	agentID     string
	issueID     string
}

func newPolicyWakeupFixture(t *testing.T, slug string) *policyWakeupFixture {
	t.Helper()
	pool := newResolveOriginatorPool(t)
	tag := slug + "-" + uuid.NewString()[:8]
	f := testutil.New(pool, "", "")

	publisherWS := f.Workspace(t, "Policy publisher "+tag, "policy-pub-"+tag)
	publisherOwner := f.User(t, "Policy publisher owner "+tag, "policy-pub-owner-"+tag+"@example.com")
	receiverWS := f.Workspace(t, "Policy receiver "+tag, "policy-recv-"+tag)
	ownerID := f.User(t, "Policy receiver owner "+tag, "policy-recv-owner-"+tag+"@example.com")
	f.Member(t, receiverWS, ownerID, "owner")

	runtimeID := f.Runtime(t, "Policy shared runtime "+tag, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     publisherOwner,
	})
	agentID := f.Agent(t, "Policy shared agent "+tag, runtimeID, testutil.Cols{
		"workspace_id":    publisherWS,
		"owner_id":        publisherOwner,
		"permission_mode": "private",
	})
	f.Insert(t, "agent_workspace_share", testutil.Cols{
		"agent_id": agentID, "workspace_id": receiverWS, "created_by": ownerID, "status": sharing.StatusActive,
	})
	issueID := f.Issue(t, "Policy wakeup "+tag, testutil.Cols{
		"workspace_id": receiverWS,
		"creator_type": "member",
		"creator_id":   ownerID,
	})
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN (SELECT id FROM issue_wakeup WHERE workspace_id=$1)", receiverWS)
		_, _ = pool.Exec(context.Background(), "DELETE FROM agent_task_queue WHERE issue_id=$1", issueID)
		_, _ = pool.Exec(context.Background(), "DELETE FROM issue_wakeup WHERE workspace_id=$1", receiverWS)
	})

	q := db.New(pool)
	return &policyWakeupFixture{
		pool:        pool,
		q:           q,
		svc:         &IssueWakeupService{Tasks: &TaskService{Queries: q, TxStarter: pool, Bus: events.New()}},
		publisherWS: publisherWS,
		receiverWS:  receiverWS,
		ownerID:     ownerID,
		agentID:     agentID,
		issueID:     issueID,
	}
}

func (f *policyWakeupFixture) createRule(t *testing.T) db.IssueWakeup {
	t.Helper()
	rule, err := f.svc.Create(context.Background(),
		util.MustParseUUID(f.issueID), util.MustParseUUID(f.ownerID), pgtype.UUID{},
		WakeupInput{AgentID: f.agentID, Kind: "event", EventTypes: []string{"comment.created"}, Instruction: "Review the issue"})
	if err != nil {
		t.Fatalf("create wakeup rule: %v", err)
	}
	return rule
}

func (f *policyWakeupFixture) setPolicy(t *testing.T, policy string) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(),
		`UPDATE workspace SET settings=jsonb_build_object('foreign_agent_policy',$1::text) WHERE id=$2`,
		policy, f.receiverWS); err != nil {
		t.Fatalf("set foreign agent policy %q: %v", policy, err)
	}
}

func (f *policyWakeupFixture) rule(t *testing.T, id pgtype.UUID) db.IssueWakeup {
	t.Helper()
	got, err := f.q.GetIssueWakeup(context.Background(), db.GetIssueWakeupParams{
		ID: id, WorkspaceID: util.MustParseUUID(f.receiverWS),
	})
	if err != nil {
		t.Fatalf("load wakeup rule: %v", err)
	}
	return got
}

// AC1: the dispatch-time authorization failure from an explicit policy deny is
// recorded as policy_denied, with disabled_at stamped as before.
func TestIssueWakeupPolicyDenyRecordsDisabledReason(t *testing.T) {
	fx := newPolicyWakeupFixture(t, "wakeup-policy-denied")
	rule := fx.createRule(t)
	fx.setPolicy(t, sharing.PolicyDeny)

	if err := fx.svc.dispatch(context.Background(), rule); err != nil {
		t.Fatalf("dispatch under policy deny: %v", err)
	}

	got := fx.rule(t, rule.ID)
	if got.Enabled {
		t.Fatal("policy deny must disable the rule")
	}
	if !got.DisabledAt.Valid {
		t.Fatal("policy deny must stamp disabled_at")
	}
	if !got.DisabledReason.Valid || got.DisabledReason.String != sharing.WakeupDisabledPolicyDenied {
		t.Fatalf("disabled_reason = %v, want %q", got.DisabledReason, sharing.WakeupDisabledPolicyDenied)
	}
	if !got.LastError.Valid {
		t.Fatal("the existing last_error text must stay")
	}
}

// A manual disable followed by a policy deny must not acquire a policy marker:
// otherwise the next deny→allow switch would revive a rule a person parked.
func TestWakeupDispatchKeepsManualDisableReason(t *testing.T) {
	fx := newPolicyWakeupFixture(t, "wakeup-policy-manual")
	rule := fx.createRule(t)
	fx.setPolicy(t, sharing.PolicyDeny)
	if _, err := fx.pool.Exec(context.Background(),
		`UPDATE issue_wakeup SET enabled=false,disabled_at=now() WHERE id=$1`, rule.ID); err != nil {
		t.Fatalf("manually disable rule: %v", err)
	}

	if err := fx.svc.dispatch(context.Background(), rule); err != nil {
		t.Fatalf("dispatch an already disabled rule: %v", err)
	}

	got := fx.rule(t, rule.ID)
	if got.Enabled {
		t.Fatal("the dispatch cleanup must leave the rule disabled")
	}
	if got.DisabledReason.Valid {
		t.Fatalf("disabled_reason = %q, want NULL for a manual disable", got.DisabledReason.String)
	}
}

// Turning a rule back on drops the policy marker, so a later manual disable
// cannot be mistaken for a policy-caused one.
func TestWakeupEnableClearsPolicyDisableReason(t *testing.T) {
	fx := newPolicyWakeupFixture(t, "wakeup-policy-enable")
	rule := fx.createRule(t)
	fx.setPolicy(t, sharing.PolicyDeny)
	if err := fx.svc.dispatch(context.Background(), rule); err != nil {
		t.Fatalf("dispatch under policy deny: %v", err)
	}
	disabled := fx.rule(t, rule.ID)
	// Heal the policy without the recovery path so only Enable can clear it.
	fx.setPolicy(t, sharing.PolicyAllow)

	restored, err := fx.svc.Enable(context.Background(),
		util.MustParseUUID(fx.issueID), util.MustParseUUID(fx.ownerID), pgtype.UUID{}, rule.ID,
		WakeupEnableInput{Revision: disabled.Revision})
	if err != nil {
		t.Fatalf("enable the rule again: %v", err)
	}
	if !restored.Enabled || restored.DisabledAt.Valid || restored.DisabledReason.Valid {
		t.Fatalf("rule after enable = enabled:%t disabled_at:%v disabled_reason:%v, want on and cleared",
			restored.Enabled, restored.DisabledAt, restored.DisabledReason)
	}
}

// The publisher workspace is not a caller workspace: a same-workspace agent is
// never classified through the sharing policy. Guard the fixture itself so a
// broken fixture cannot make the cases above pass for the wrong reason.
func TestPolicyWakeupFixtureAgentIsShared(t *testing.T) {
	fx := newPolicyWakeupFixture(t, "wakeup-policy-fixture")
	agent, err := fx.q.GetAgentInWorkspace(context.Background(), db.GetAgentInWorkspaceParams{
		ID: util.MustParseUUID(fx.agentID), WorkspaceID: util.MustParseUUID(fx.receiverWS),
	})
	if err != nil {
		t.Fatalf("shared agent must be addressable from the receiver workspace: %v", err)
	}
	if util.UUIDToString(agent.WorkspaceID) != fx.publisherWS {
		t.Fatalf("agent workspace = %s, want publisher %s", util.UUIDToString(agent.WorkspaceID), fx.publisherWS)
	}
}
