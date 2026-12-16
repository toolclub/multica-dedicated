// 入口级 channel 准入用例（spec AD-1 concern）：走 Router.Handle 的真实入口，用
// 真实 TaskService 判定共享到达的智能体。把 inst.WorkspaceID 改回 agent 的发布方
// 工作区时，active-share 用例会红（接收方成员不是发布方成员）。 by AI.Coding
package engine

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type channelSharingFixture struct {
	agentID    pgtype.UUID
	senderID   pgtype.UUID
	receiverWS pgtype.UUID
	shareID    string
}

func seedChannelSharingFixture(t *testing.T, pool *pgxpool.Pool) channelSharingFixture {
	t.Helper()
	tag := uuid.NewString()[:8]
	f := testutil.New(pool, "", "")
	publisherWS := f.Workspace(t, "ch-pub "+tag, "ch-pub-"+tag)
	owner := f.User(t, "Ch Owner "+tag, "ch-owner-"+tag+"@example.com")
	receiverWS := f.Workspace(t, "ch-recv "+tag, "ch-recv-"+tag)
	sender := f.User(t, "Ch Sender "+tag, "ch-sender-"+tag+"@example.com")
	f.Member(t, receiverWS, sender, "member")
	runtimeID := f.Runtime(t, "ch-runtime "+tag, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     owner,
	})
	agentID := f.Agent(t, "ch-shared "+tag, runtimeID, testutil.Cols{
		"workspace_id":    publisherWS,
		"owner_id":        owner,
		"permission_mode": "private",
		"visibility":      "workspace",
	})
	shareID := f.Insert(t, "agent_workspace_share", testutil.Cols{
		"agent_id": agentID, "workspace_id": receiverWS, "created_by": sender, "status": "active",
	})
	return channelSharingFixture{
		agentID:    util.MustParseUUID(agentID),
		senderID:   util.MustParseUUID(sender),
		receiverWS: util.MustParseUUID(receiverWS),
		shareID:    shareID,
	}
}

func (f channelSharingFixture) router(t *testing.T, pool *pgxpool.Pool) *harness {
	t.Helper()
	h := newHarness(t)
	h.inst.inst.WorkspaceID = f.receiverWS
	h.inst.inst.AgentID = f.agentID
	h.ident.id = ResolvedIdentity{UserID: f.senderID}
	h.router = NewRouter(h.issues,
		&service.TaskService{Queries: db.New(pool)},
		h.reader, RouterConfig{Logger: discardLogger(), Lifecycle: h.lifecycle})
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst, Identity: h.ident, Dedup: h.dedup,
		Session: h.binder, Audit: h.audit, Replier: h.replier,
		Typing: h.typing, Media: h.media, OriginType: "lark_chat",
	})
	return h
}

// A shared PRIVATE agent is admitted to a receiver member on the real channel
// entry. This is the AC5 regression: the gate must judge inst.WorkspaceID (the
// receiver), not the agent's publisher workspace.
func TestRouterSharedPrivateAgentAdmittedForReceiver(t *testing.T) {
	pool := invokeGateTestDB(t)
	f := seedChannelSharingFixture(t, pool)
	h := f.router(t, pool)

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if r, _ := h.audit.last(); r == DropReasonInvokeDenied {
		t.Fatalf("audited invocation_not_allowed for a shared private agent: %s", r)
	}
	for _, res := range h.replier.calls() {
		if res.Outcome == OutcomeInvokeDenied {
			t.Fatalf("receiver member was told invocation_not_allowed: %+v", res)
		}
	}
}

// Rejected and policy-denied shares are dropped at the same entry.
func TestRouterSharedAgentDeniedOnEntry(t *testing.T) {
	pool := invokeGateTestDB(t)
	ctx := context.Background()
	f := seedChannelSharingFixture(t, pool)
	h := f.router(t, pool)

	if _, err := pool.Exec(ctx, `UPDATE agent_workspace_share SET status = 'rejected' WHERE id = $1`, f.shareID); err != nil {
		t.Fatalf("reject share: %v", err)
	}
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("rejected share must be a drop, not an error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonInvokeDenied {
		t.Fatalf("rejected share audit = %q, want invocation_not_allowed", r)
	}

	if _, err := pool.Exec(ctx, `UPDATE agent_workspace_share SET status = 'active' WHERE id = $1`, f.shareID); err != nil {
		t.Fatalf("reactivate share: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE workspace SET settings = jsonb_build_object('foreign_agent_policy', 'deny'::text) WHERE id = $1
	`, util.UUIDToString(f.receiverWS)); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	if err := h.router.Handle(context.Background(), p2pMessage(t)); err != nil {
		t.Fatalf("policy deny must be a drop, not an error: %v", err)
	}
	if r, _ := h.audit.last(); r != DropReasonInvokeDenied {
		t.Fatalf("policy deny audit = %q, want invocation_not_allowed", r)
	}
}

// A lookup failure inside the shared verdict must RELEASE (retry), never deny:
// the platform's redelivery is still the message's chance.
func TestRouterSharedAgentLookupFailureReleases(t *testing.T) {
	pool := invokeGateTestDB(t)
	f := seedChannelSharingFixture(t, pool)
	h := newHarness(t)
	h.inst.inst.WorkspaceID = f.receiverWS
	h.inst.inst.AgentID = f.agentID
	h.ident.id = ResolvedIdentity{UserID: f.senderID}
	h.router = NewRouter(h.issues,
		&service.TaskService{Queries: db.New(failQuery{inner: pool, match: "FROM workspace"})},
		h.reader, RouterConfig{Logger: discardLogger(), Lifecycle: h.lifecycle})
	h.router.Register(channel.TypeFeishu, ResolverSet{
		Installation: h.inst, Identity: h.ident, Dedup: h.dedup,
		Session: h.binder, Audit: h.audit, Replier: h.replier,
		Typing: h.typing, Media: h.media, OriginType: "lark_chat",
	})

	if err := h.router.Handle(context.Background(), p2pMessage(t)); err == nil {
		t.Fatal("a failed policy lookup must surface as an error so the message is released")
	}
	if h.dedup.marks() != 0 || h.dedup.releases() != 1 {
		t.Fatalf("marks=%d releases=%d, want 0/1", h.dedup.marks(), h.dedup.releases())
	}
}
