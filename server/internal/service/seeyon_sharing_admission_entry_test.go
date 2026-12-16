// 入口级准入用例（spec AD-1 concern）：不经过叶子谓词，直接驱动 autopilot 的
// shouldSkipDispatch 与 issue wakeup 的 authorize，证明"调用方工作区"在真实
// 入口上被正确传入——把参数改回发布方工作区时，这些用例会红。 by AI.Coding
package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type sharingEntryFixture struct {
	publisherWS pgtype.UUID
	receiverWS  pgtype.UUID
	agentID     pgtype.UUID
	senderID    pgtype.UUID
	shareID     string
}

func newSharingEntryFixture(t *testing.T, pool *pgxpool.Pool, slug string) sharingEntryFixture {
	t.Helper()
	tag := slug + "-" + uuid.NewString()[:8]
	f := testutil.New(pool, "", "")
	publisherWS := f.Workspace(t, "publisher "+tag, "pub-"+tag)
	owner := f.User(t, "Owner "+tag, "owner-"+tag+"@example.com")
	receiverWS := f.Workspace(t, "receiver "+tag, "recv-"+tag)
	sender := f.User(t, "Sender "+tag, "sender-"+tag+"@example.com")
	f.Member(t, receiverWS, sender, "member")
	runtimeID := f.Runtime(t, "runtime "+tag, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     owner,
	})
	agentID := f.Agent(t, "shared agent "+tag, runtimeID, testutil.Cols{
		"workspace_id":    publisherWS,
		"owner_id":        owner,
		"permission_mode": "private",
	})
	shareID := f.Insert(t, "agent_workspace_share", testutil.Cols{
		"agent_id": agentID, "workspace_id": receiverWS, "created_by": sender, "status": "active",
	})
	return sharingEntryFixture{
		publisherWS: util.MustParseUUID(publisherWS),
		receiverWS:  util.MustParseUUID(receiverWS),
		agentID:     util.MustParseUUID(agentID),
		senderID:    util.MustParseUUID(sender),
		shareID:     shareID,
	}
}

func (f sharingEntryFixture) setStatus(t *testing.T, pool *pgxpool.Pool, status string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`UPDATE agent_workspace_share SET status = $1 WHERE id = $2`, status, f.shareID); err != nil {
		t.Fatalf("set share status: %v", err)
	}
}

func (f sharingEntryFixture) setConfirmationPolicy(t *testing.T, pool *pgxpool.Pool, policy string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`UPDATE workspace SET settings = jsonb_build_object('foreign_agent_policy', $1::text) WHERE id = $2`,
		policy, util.UUIDToString(f.receiverWS)); err != nil {
		t.Fatalf("set foreign agent policy: %v", err)
	}
}

func (f sharingEntryFixture) agent(t *testing.T, pool *pgxpool.Pool) db.Agent {
	t.Helper()
	agent, err := db.New(pool).GetAgent(context.Background(), f.agentID)
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	return agent
}

// Autopilot's real admission entry: a MANUAL dispatch judges the clicker in the
// AUTOPILOT's workspace. A shared private agent whose share is active must pass;
// policy deny and a rejected share must skip.
func TestAutopilotShouldSkipDispatchUsesCallerWorkspace(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	f := newSharingEntryFixture(t, pool, "autopilot-entry")
	svc := &AutopilotService{Queries: db.New(pool), TaskSvc: &TaskService{Queries: db.New(pool)}}
	ap := db.Autopilot{
		ID:            dbid16(1),
		WorkspaceID:   f.receiverWS,
		AssigneeType:  "agent",
		AssigneeID:    f.agentID,
		ExecutionMode: "run_only",
		Status:        "active",
	}

	reason, _, skip := svc.shouldSkipDispatch(ctx, ap, f.senderID, pgtype.UUID{})
	if skip {
		t.Fatalf("active share must admit a manual dispatch, skipped with %q (%s)", reason, reason)
	}

	f.setStatus(t, pool, sharing.StatusRejected)
	if reason, code, skip := svc.shouldSkipDispatch(ctx, ap, f.senderID, pgtype.UUID{}); !skip || code != dispatch.ReasonInvocationNotAllowed {
		t.Fatalf("rejected share must skip with invocation_not_allowed, got skip=%v code=%s reason=%q", skip, code, reason)
	}

	f.setStatus(t, pool, sharing.StatusActive)
	f.setConfirmationPolicy(t, pool, sharing.PolicyDeny)
	if reason, code, skip := svc.shouldSkipDispatch(ctx, ap, f.senderID, pgtype.UUID{}); !skip || code != dispatch.ReasonInvocationNotAllowed {
		t.Fatalf("policy deny must skip with invocation_not_allowed, got skip=%v code=%s reason=%q", skip, code, reason)
	}
}

// Issue wakeup's real admission entry: authorize judges the rule owner in the
// rule's workspace. A shared private agent with an active share passes; rejected
// and policy deny fail closed.
func TestIssueWakeupAuthorizeUsesRuleWorkspace(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	f := newSharingEntryFixture(t, pool, "wakeup-entry")
	q := db.New(pool)
	svc := &IssueWakeupService{Tasks: &TaskService{Queries: q}}
	agent := f.agent(t, pool)

	if err := svc.authorize(ctx, q, f.receiverWS, f.senderID, agent); err != nil {
		t.Fatalf("active share must authorize the rule owner: %v", err)
	}

	f.setStatus(t, pool, sharing.StatusRejected)
	if err := svc.authorize(ctx, q, f.receiverWS, f.senderID, agent); !errors.Is(err, ErrWakeupForbidden) {
		t.Fatalf("rejected share error = %v, want ErrWakeupForbidden", err)
	}

	f.setStatus(t, pool, sharing.StatusActive)
	f.setConfirmationPolicy(t, pool, sharing.PolicyDeny)
	if err := svc.authorize(ctx, q, f.receiverWS, f.senderID, agent); !errors.Is(err, ErrWakeupForbidden) {
		t.Fatalf("policy deny error = %v, want ErrWakeupForbidden", err)
	}
}

// Regression: a LOCAL private agent is still refused for a non-owner member on
// both entries (the convergence must not widen the in-workspace rules).
func TestEntryGatesKeepLocalPrivateAgentClosed(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	f := testutil.New(pool, "", "")
	tag := "local-private-" + uuid.NewString()[:8]
	ws := f.Workspace(t, "local "+tag, "local-"+tag)
	owner := f.User(t, "Local Owner "+tag, "local-owner-"+tag+"@example.com")
	member := f.User(t, "Local Member "+tag, "local-member-"+tag+"@example.com")
	f.Member(t, ws, owner, "owner")
	f.Member(t, ws, member, "member")
	runtimeID := f.Runtime(t, "local runtime "+tag, testutil.Cols{"workspace_id": ws, "owner_id": owner})
	agentID := f.Agent(t, "local private "+tag, runtimeID, testutil.Cols{
		"workspace_id": ws, "owner_id": owner, "permission_mode": "private",
	})
	agent, err := q.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	memberUUID := util.MustParseUUID(member)
	wsUUID := util.MustParseUUID(ws)
	wakeups := &IssueWakeupService{Tasks: &TaskService{Queries: q}}
	if err := wakeups.authorize(ctx, q, wsUUID, memberUUID, agent); !errors.Is(err, ErrWakeupForbidden) {
		t.Fatalf("wakeup local private error = %v, want ErrWakeupForbidden", err)
	}
	autopilots := &AutopilotService{Queries: q, TaskSvc: &TaskService{Queries: q}}
	ap := db.Autopilot{
		ID:            dbid16(2),
		WorkspaceID:   wsUUID,
		AssigneeType:  "agent",
		AssigneeID:    util.MustParseUUID(agentID),
		ExecutionMode: "run_only",
		Status:        "active",
	}
	if reason, _, skip := autopilots.shouldSkipDispatch(ctx, ap, memberUUID, pgtype.UUID{}); !skip {
		t.Fatalf("autopilot local private must skip, got reason=%q", reason)
	}
	// The owner still passes (the fixtures' runtime is owned by them).
	if reason, _, skip := autopilots.shouldSkipDispatch(ctx, ap, util.MustParseUUID(owner), pgtype.UUID{}); skip {
		t.Fatalf("autopilot owner must not be skipped: %s", reason)
	}
}

func dbid16(seed byte) pgtype.UUID {
	var b [16]byte
	b[15] = seed
	return pgtype.UUID{Bytes: b, Valid: true}
}
