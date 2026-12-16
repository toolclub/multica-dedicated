package sharedruntime

import (
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"testing"
)

func TestBindingMatchesExecutionOwnership(t *testing.T) {
	a := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	b := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	for _, tc := range []struct {
		name, visibility string
		owner, editor    pgtype.UUID
		want             bool
	}{
		{"A chooses B public", "public", b, a, true},
		{"B admin chooses B public for A", "public", b, b, true},
		{"A chooses own private", "private", a, a, true},
		{"A chooses B private", "private", b, a, false},
		{"B admin chooses B private for A", "private", b, b, false},
		{"B admin chooses A private", "private", a, b, false},
		{"ownerless public", "public", pgtype.UUID{}, a, false},
		{"unknown visibility", "future", a, a, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanBind(db.Agent{OwnerID: a}, db.AgentRuntime{OwnerID: tc.owner, Visibility: tc.visibility}, tc.editor); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestSharedRuntimeBindingNeedsConsentForBothParties(t *testing.T) {
	owner := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	member := pgtype.UUID{Bytes: [16]byte{4}, Valid: true}
	outsider := pgtype.UUID{Bytes: [16]byte{5}, Valid: true}
	shared := db.AgentRuntime{OwnerID: owner, Visibility: "private", SharedWith: []pgtype.UUID{member}}

	for _, tc := range []struct {
		name       string
		editor     pgtype.UUID
		agentOwner pgtype.UUID
		want       bool
	}{
		// The owner shared the machine with `member`: both the run and the edit
		// are that member's own, so consent covers the pair.
		{"shared member binds their own agent", member, member, true},
		// Consent is per member, not per runtime: an agent owned by someone the
		// owner never shared with still cannot reach the machine.
		{"shared member binds an outsider's agent", member, outsider, false},
		{"outsider binds a shared member's agent", outsider, member, false},
		{"owner binds their own agent", owner, owner, true},
		// Consent is symmetric: the machine owner may bind an agent whose owner
		// they already shared the machine with.
		{"owner binds a shared member's agent", owner, member, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanBind(db.Agent{OwnerID: tc.agentOwner}, shared, tc.editor); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
