// A deny→allow policy switch restores the rules the policy disabled, and the
// restored rule can dispatch again (WK-3, AC2). by AI.Coding
package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// switchPolicyToAllow drives the real policy endpoint, which is the acceptance
// entry for the recovery: no shortcut through the generated query.
func (f *policyWakeupFixture) switchPolicyToAllow(t *testing.T) int64 {
	t.Helper()
	api := &sharing.API{Q: f.q, TX: f.pool}
	workspaceID := util.MustParseUUID(f.receiverWS)
	member := db.Member{
		ID:          util.MustParseUUID(f.ownerID),
		WorkspaceID: workspaceID,
		UserID:      util.MustParseUUID(f.ownerID),
		Role:        "owner",
	}
	req := httptest.NewRequest(http.MethodPut, "/api/foreign-agent-policy", strings.NewReader(`{"policy":"allow"}`))
	req = req.WithContext(middleware.SetMemberContext(req.Context(), f.receiverWS, member))
	rec := httptest.NewRecorder()
	api.PutPolicy(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("switch policy to allow: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Policy           string `json:"policy"`
		Applied          bool   `json:"applied"`
		ReenabledWakeups int64  `json:"reenabled_wakeups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode policy response: %v (%s)", err, rec.Body.String())
	}
	if body.Policy != sharing.PolicyAllow || !body.Applied {
		t.Fatalf("policy response = %+v, want allow and applied", body)
	}
	return body.ReenabledWakeups
}

// AC2: deny disables the rule, allow restores every cleared column, and the
// next dispatch creates the run it was denied before.
func TestWakeupPolicySwitchRestoresDeniedRule(t *testing.T) {
	fx := newPolicyWakeupFixture(t, "wakeup-policy-restore")
	ctx := context.Background()
	rule := fx.createRule(t)
	fx.setPolicy(t, sharing.PolicyDeny)
	if err := fx.svc.dispatch(ctx, rule); err != nil {
		t.Fatalf("dispatch under policy deny: %v", err)
	}
	denied := fx.rule(t, rule.ID)
	if denied.Enabled || !denied.DisabledAt.Valid || denied.DisabledReason.String != sharing.WakeupDisabledPolicyDenied {
		t.Fatalf("rule under deny = %+v, want disabled with policy_denied", denied)
	}

	if reenabled := fx.switchPolicyToAllow(t); reenabled < 1 {
		t.Fatalf("reenabled_wakeups = %d, want at least 1", reenabled)
	}

	restored := fx.rule(t, rule.ID)
	if !restored.Enabled {
		t.Fatal("allow must re-enable the policy-disabled rule")
	}
	if restored.DisabledAt.Valid || restored.DisabledReason.Valid || restored.LastError.Valid {
		t.Fatalf("restored rule = disabled_at:%v disabled_reason:%v last_error:%v, want all cleared",
			restored.DisabledAt, restored.DisabledReason, restored.LastError)
	}

	// "Wake now" records one input and dispatches through the ordinary path:
	// the restored rule must be able to create a run again.
	if err := fx.svc.Trigger(ctx, util.MustParseUUID(fx.issueID), rule.ID, util.MustParseUUID(fx.ownerID)); err != nil {
		t.Fatalf("trigger the restored rule: %v", err)
	}
	var runs int
	if err := fx.pool.QueryRow(ctx,
		`SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1`,
		util.UUIDToString(rule.ID)).Scan(&runs); err != nil {
		t.Fatalf("count wakeup runs: %v", err)
	}
	if runs != 1 {
		t.Fatalf("restored rule created %d runs, want 1", runs)
	}
}

// The policy marker is what makes the rule recoverable: a rule that allow
// changes but no policy reason (a plain local failure) stays where it was.
func TestWakeupPolicySwitchLeavesUnmarkedRuleOff(t *testing.T) {
	fx := newPolicyWakeupFixture(t, "wakeup-policy-unmarked")
	ctx := context.Background()
	rule := fx.createRule(t)
	if _, err := fx.pool.Exec(ctx,
		`UPDATE issue_wakeup SET enabled=false,disabled_at=now(),disabled_reason=$2 WHERE id=$1`,
		rule.ID, sharing.WakeupDisabledForbidden); err != nil {
		t.Fatalf("seed forbidden disable: %v", err)
	}
	fx.setPolicy(t, sharing.PolicyDeny)

	if reenabled := fx.switchPolicyToAllow(t); reenabled != 0 {
		t.Fatalf("reenabled_wakeups = %d, want 0 for a forbidden rule", reenabled)
	}
	got := fx.rule(t, rule.ID)
	if got.Enabled || got.DisabledReason.String != sharing.WakeupDisabledForbidden {
		t.Fatalf("forbidden rule after allow switch = %+v, want still disabled", got)
	}
}
