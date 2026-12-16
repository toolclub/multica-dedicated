// The policy switch is the only path that restores policy-disabled wakeup
// rules. It must recover exactly the two policy reasons, in the same workspace,
// inside the policy transaction (WK-3/WK-4, AC3/AC4). by AI.Coding
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// policyRecoveryRow is one issue_wakeup state as the recovery cares about it.
type policyRecoveryRow struct {
	Enabled        bool
	DisabledAt     pgtype.Timestamptz
	DisabledReason pgtype.Text
	LastError      pgtype.Text
}

// insertPolicyRecoveryWakeup seeds one rule directly: the recovery query is a
// pure workspace-scoped DB operation, so the rule does not need a real issue or
// agent row. An empty reason means NULL (a manual disable).
func insertPolicyRecoveryWakeup(t *testing.T, workspaceID, reason string, enabled bool) string {
	t.Helper()
	var disabledAt, lastError any
	var reasonArg any
	if !enabled {
		disabledAt = time.Now().UTC()
		lastError = "Wakeup disabled: issue closed or permission unavailable"
	}
	if reason != "" {
		reasonArg = reason
	}
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO issue_wakeup (
			id, workspace_id, issue_id, agent_id, created_by, instruction,
			kind, mode, event_types, timezone, enabled, disabled_at, disabled_reason, last_error
		) VALUES (
			gen_random_uuid(), $1, gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), 'recover me',
			'event', 'once', '{}', 'UTC', $2, $3, $4, $5
		) RETURNING id
	`, workspaceID, enabled, disabledAt, reasonArg, lastError).Scan(&id); err != nil {
		t.Fatalf("insert issue_wakeup: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_wakeup WHERE id=$1`, id)
	})
	return id
}

func loadPolicyRecoveryWakeup(t *testing.T, id string) policyRecoveryRow {
	t.Helper()
	var row policyRecoveryRow
	if err := testPool.QueryRow(context.Background(), `
		SELECT enabled, disabled_at, disabled_reason, last_error FROM issue_wakeup WHERE id=$1
	`, id).Scan(&row.Enabled, &row.DisabledAt, &row.DisabledReason, &row.LastError); err != nil {
		t.Fatalf("load issue_wakeup %s: %v", id, err)
	}
	return row
}

// putPolicyAs drives the real endpoint as the workspace owner.
func putPolicyAs(t *testing.T, api *sharing.API, workspaceID string, owner db.Member, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/foreign-agent-policy", strings.NewReader(body))
	req = req.WithContext(middleware.SetMemberContext(req.Context(), workspaceID, owner))
	rec := httptest.NewRecorder()
	api.PutPolicy(rec, req)
	return rec
}

func decodedPolicyResponse(t *testing.T, rec *httptest.ResponseRecorder) (policy string, applied bool, reenabled int64) {
	t.Helper()
	var out struct {
		Policy           string `json:"policy"`
		Applied          bool   `json:"applied"`
		ReenabledWakeups int64  `json:"reenabled_wakeups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode policy response: %v (%s)", err, rec.Body.String())
	}
	return out.Policy, out.Applied, out.ReenabledWakeups
}

// setStoredPolicy writes the previous policy without going through the
// endpoint, so a test can start from "the workspace is denied" cheaply.
func setStoredPolicy(t *testing.T, workspaceID, policy string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(),
		`UPDATE workspace SET settings=jsonb_build_object('foreign_agent_policy',$1::text) WHERE id=$2`,
		policy, workspaceID); err != nil {
		t.Fatalf("store policy %q: %v", policy, err)
	}
}

func storedPolicy(t *testing.T, workspaceID string) string {
	t.Helper()
	var settings []byte
	if err := testPool.QueryRow(context.Background(), `SELECT settings FROM workspace WHERE id=$1`, workspaceID).Scan(&settings); err != nil {
		t.Fatalf("load workspace settings: %v", err)
	}
	return sharing.ParsePolicy(settings)
}

// AC3: only policy_denied and policy_unavailable are restored. forbidden and
// NULL (manual) stay off, other workspaces are untouched, and deny preflight
// does not recover anything.
func TestPolicySwitchRecoversOnlyPolicyWakeups(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	recvWS, ownerID := seedWorkspace(t, "policy-recovery")
	owner := loadMemberRow(t, recvWS, ownerID)

	// A live share makes the deny request require confirmation, which is the
	// preflight branch that must not recover.
	srcWS, srcOwner := seedWorkspace(t, "policy-recovery-src")
	agentID := dbfx.Agent(t, "policy-recovery-agent", testRuntimeID, testutil.Cols{
		"workspace_id":    srcWS,
		"owner_id":        srcOwner,
		"permission_mode": "public_to",
	})
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, agentID, recvWS, testUserID); err != nil {
		t.Fatalf("seed active share: %v", err)
	}

	deniedID := insertPolicyRecoveryWakeup(t, recvWS, sharing.WakeupDisabledPolicyDenied, false)
	unavailableID := insertPolicyRecoveryWakeup(t, recvWS, sharing.WakeupDisabledPolicyUnavailable, false)
	forbiddenID := insertPolicyRecoveryWakeup(t, recvWS, sharing.WakeupDisabledForbidden, false)
	manualID := insertPolicyRecoveryWakeup(t, recvWS, "", false)
	enabledID := insertPolicyRecoveryWakeup(t, recvWS, "", true)

	otherWS, _ := seedWorkspace(t, "policy-recovery-other")
	otherID := insertPolicyRecoveryWakeup(t, otherWS, sharing.WakeupDisabledPolicyDenied, false)

	api := &sharing.API{Q: testHandler.Queries, TX: testHandler.TxStarter}

	// 1) Deny without confirm: preflight only, no write, no recovery.
	rec := putPolicyAs(t, api, recvWS, owner, `{"policy":"deny"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("deny preflight: %d %s", rec.Code, rec.Body.String())
	}
	if _, applied, reenabled := decodedPolicyResponse(t, rec); applied || reenabled != 0 {
		t.Fatalf("preflight applied=%t reenabled=%d, want false/0", applied, reenabled)
	}
	if got := storedPolicy(t, recvWS); got != sharing.PolicyAllow {
		t.Fatalf("preflight stored policy = %q, want allow", got)
	}
	if got := loadPolicyRecoveryWakeup(t, deniedID); got.Enabled {
		t.Fatal("preflight must not re-enable a policy-disabled rule")
	}

	// 2) Confirmed deny: writes the policy, still no recovery.
	rec = putPolicyAs(t, api, recvWS, owner, `{"policy":"deny","confirm":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm deny: %d %s", rec.Code, rec.Body.String())
	}
	if _, applied, reenabled := decodedPolicyResponse(t, rec); !applied || reenabled != 0 {
		t.Fatalf("deny applied=%t reenabled=%d, want true/0", applied, reenabled)
	}
	if got := storedPolicy(t, recvWS); got != sharing.PolicyDeny {
		t.Fatalf("stored policy = %q, want deny", got)
	}

	// 3) deny → allow: restores exactly the two policy reasons.
	rec = putPolicyAs(t, api, recvWS, owner, `{"policy":"allow"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body.String())
	}
	policy, applied, reenabled := decodedPolicyResponse(t, rec)
	if policy != sharing.PolicyAllow || !applied {
		t.Fatalf("allow response policy=%q applied=%t", policy, applied)
	}
	if reenabled != 2 {
		t.Fatalf("reenabled_wakeups = %d, want 2 (policy_denied + policy_unavailable)", reenabled)
	}

	for _, id := range []string{deniedID, unavailableID} {
		got := loadPolicyRecoveryWakeup(t, id)
		if !got.Enabled || got.DisabledAt.Valid || got.DisabledReason.Valid || got.LastError.Valid {
			t.Fatalf("policy-disabled rule %s after allow = %+v, want restored and cleared", id, got)
		}
	}
	for _, id := range []string{forbiddenID, manualID} {
		got := loadPolicyRecoveryWakeup(t, id)
		if got.Enabled {
			t.Fatalf("rule %s (forbidden or manual) must stay disabled", id)
		}
	}
	if got := loadPolicyRecoveryWakeup(t, forbiddenID); got.DisabledReason.String != sharing.WakeupDisabledForbidden {
		t.Fatalf("forbidden rule reason = %q, want unchanged", got.DisabledReason.String)
	}
	if got := loadPolicyRecoveryWakeup(t, manualID); got.DisabledReason.Valid {
		t.Fatalf("manual rule reason = %q, want NULL", got.DisabledReason.String)
	}
	if got := loadPolicyRecoveryWakeup(t, enabledID); !got.Enabled {
		t.Fatal("an enabled rule must not be touched by the recovery")
	}
	if got := loadPolicyRecoveryWakeup(t, otherID); got.Enabled {
		t.Fatal("the recovery must not touch another workspace's rules")
	}
}

// AC4: a rule disabled because the policy/share read failed is recoverable by
// the same deny→allow switch; the read failure itself stays fail-closed (the
// classification unit test covers that half).
func TestPolicySwitchRestoresPolicyUnavailableWakeups(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	recvWS, ownerID := seedWorkspace(t, "policy-unavailable")
	owner := loadMemberRow(t, recvWS, ownerID)
	setStoredPolicy(t, recvWS, sharing.PolicyDeny)
	id := insertPolicyRecoveryWakeup(t, recvWS, sharing.WakeupDisabledPolicyUnavailable, false)

	api := &sharing.API{Q: testHandler.Queries, TX: testHandler.TxStarter}
	rec := putPolicyAs(t, api, recvWS, owner, `{"policy":"allow"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("allow after a read-failure disable: %d %s", rec.Code, rec.Body.String())
	}
	if _, _, reenabled := decodedPolicyResponse(t, rec); reenabled != 1 {
		t.Fatalf("reenabled_wakeups = %d, want 1", reenabled)
	}
	got := loadPolicyRecoveryWakeup(t, id)
	if !got.Enabled || got.DisabledAt.Valid || got.DisabledReason.Valid || got.LastError.Valid {
		t.Fatalf("policy_unavailable rule after allow = %+v, want restored and cleared", got)
	}
}

// failingPolicySwitchTx makes the policy transaction fail before any write.
type failingPolicySwitchTx struct{}

func (failingPolicySwitchTx) Begin(context.Context) (pgx.Tx, error) {
	return nil, errors.New("injected policy transaction failure")
}

// The policy and the recovery commit together: a transaction failure returns
// 500 and leaves both the stored policy and the rule untouched.
func TestPolicySwitchTransactionFailureLeavesPolicyAndRules(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	recvWS, ownerID := seedWorkspace(t, "policy-tx-failure")
	owner := loadMemberRow(t, recvWS, ownerID)
	setStoredPolicy(t, recvWS, sharing.PolicyDeny)
	id := insertPolicyRecoveryWakeup(t, recvWS, sharing.WakeupDisabledPolicyDenied, false)

	api := &sharing.API{Q: testHandler.Queries, TX: failingPolicySwitchTx{}}
	rec := putPolicyAs(t, api, recvWS, owner, `{"policy":"allow"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed transaction status = %d, want 500 (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "failed_to_update_policy") {
		t.Fatalf("failed transaction body = %s, want failed_to_update_policy", rec.Body.String())
	}
	if got := storedPolicy(t, recvWS); got != sharing.PolicyDeny {
		t.Fatalf("stored policy after failed transaction = %q, want deny (no write)", got)
	}
	if got := loadPolicyRecoveryWakeup(t, id); got.Enabled {
		t.Fatal("a failed transaction must not re-enable the rule")
	}
}
