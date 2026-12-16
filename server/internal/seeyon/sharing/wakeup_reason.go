package sharing

import (
	"context"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Disabled-reason codes stamped on issue_wakeup.disabled_reason when the
// dispatcher turns a rule off after a failed dispatch-time authorization.
// Only the two policy codes are restored by a policy switch back to allow;
// a manual disable stays NULL and everything else is "forbidden" (WK-2/WK-4).
const (
	WakeupDisabledPolicyDenied      = "policy_denied"
	WakeupDisabledPolicyUnavailable = "policy_unavailable"
	WakeupDisabledForbidden         = "forbidden"
)

// WakeupDisabledReason classifies an ErrWakeupForbidden returned by the wakeup
// admission gate. It reuses Adapter.OutcomeErr, the same fact assembly and
// Decide the gate calls through AdmitCrossWorkspaceCaller, so the policy and
// share rules have exactly one implementation here (WK-2).
//
// A local agent never goes through the sharing decision, so any failure for it
// is "forbidden". A failed policy/share read is fail-closed and reported as
// "policy_unavailable"; an explicit policy deny is "policy_denied"; every other
// denial (revoked share, departed originator, missing runtime) is "forbidden".
func WakeupDisabledReason(ctx context.Context, q *db.Queries, agent db.Agent, workspaceID, memberUserID string) string {
	if workspaceID == "" || !agent.WorkspaceID.Valid || util.UUIDToString(agent.WorkspaceID) == workspaceID {
		return WakeupDisabledForbidden
	}
	outcome, err := (&Adapter{Queries: q}).OutcomeErr(ctx, agent, workspaceID, memberUserID)
	if err != nil {
		return WakeupDisabledPolicyUnavailable
	}
	if outcome.Reason == ReasonPolicyDeny {
		return WakeupDisabledPolicyDenied
	}
	return WakeupDisabledForbidden
}
