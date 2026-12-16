// Package sharedruntime aligns agent rebinding with private-runtime execution.
package sharedruntime

import (
	"slices"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// CanBind keeps public runtimes usable across agent owners. A private runtime
// needs its owner's consent for BOTH parties: the agent owner (who would run on
// the machine) and the editor saving the binding. Consent is ownership or an
// explicit shared_with entry — admin status is not consent, and an agent owner
// outside the list still cannot reach the machine.
//
// Execution authorization is unchanged: the delivery gate applies the same
// predicate, so a binding admitted here cannot run on a runtime that would
// reject it.
func CanBind(agent db.Agent, runtime db.AgentRuntime, editor pgtype.UUID) bool {
	if !runtime.OwnerID.Valid {
		return false
	}
	if runtime.Visibility == "public" {
		return true
	}
	if runtime.Visibility != "private" {
		return false
	}
	return allowedOn(runtime, agent.OwnerID) && allowedOn(runtime, editor)
}

func allowedOn(rt db.AgentRuntime, user pgtype.UUID) bool {
	if !user.Valid {
		return false
	}
	return rt.OwnerID == user || slices.Contains(rt.SharedWith, user)
}
