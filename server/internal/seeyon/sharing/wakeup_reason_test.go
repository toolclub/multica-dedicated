// Why a failed dispatch is recorded: only policy-caused disables may be
// restored by a policy switch. These cases pin the classification seam,
// including the fail-closed read failure (WK-2 / AC4). by AI.Coding
package sharing

import (
	"context"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A policy/share read failure disables the rule as "policy_unavailable", while
// the admission verdict itself stays denied: classification must not turn an
// unknown policy into an allowed call.
func TestWakeupDisabledReasonPolicyReadFailure(t *testing.T) {
	agent := foreignTestAgent(t)
	queries := db.New(failingDBTX{})

	reason := WakeupDisabledReason(context.Background(), queries, agent,
		"22222222-2222-2222-2222-222222222222", "user")
	if reason != WakeupDisabledPolicyUnavailable {
		t.Fatalf("reason = %q, want %q", reason, WakeupDisabledPolicyUnavailable)
	}

	outcome, err := (&Adapter{Queries: queries}).OutcomeErr(context.Background(), agent,
		"22222222-2222-2222-2222-222222222222", "user")
	if err == nil {
		t.Fatal("the injected read failure must be reported")
	}
	if outcome.Allowed {
		t.Fatal("a failed policy read must still deny the call (fail-closed)")
	}
}

// A local agent never reaches the sharing decision, so its denial is not a
// policy disable even when the workspace policy cannot be read.
func TestWakeupDisabledReasonLocalAgentIsForbidden(t *testing.T) {
	agent := foreignTestAgent(t)
	workspaceID := "11111111-1111-1111-1111-111111111111"

	reason := WakeupDisabledReason(context.Background(), db.New(failingDBTX{}), agent, workspaceID, "user")
	if reason != WakeupDisabledForbidden {
		t.Fatalf("reason = %q, want %q", reason, WakeupDisabledForbidden)
	}
}

// An empty caller workspace carries no sharing context; the rule is not marked
// as policy-caused.
func TestWakeupDisabledReasonWithoutWorkspaceIsForbidden(t *testing.T) {
	agent := foreignTestAgent(t)
	if reason := WakeupDisabledReason(context.Background(), nil, agent, "", "user"); reason != WakeupDisabledForbidden {
		t.Fatalf("reason = %q, want %q", reason, WakeupDisabledForbidden)
	}
}
