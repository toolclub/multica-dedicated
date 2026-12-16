package handler

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A runtime refusal for a shared agent must say who can repair it; the same
// refusal for a same-workspace agent must stay untouched (spec S-15).
func TestSharedRuntimeDetail(t *testing.T) {
	wsA := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	wsB := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	agent := db.Agent{WorkspaceID: wsA}

	same := sharedRuntimeDetail(agent, wsA, "agent runtime is offline")
	if same != "agent runtime is offline" {
		t.Fatalf("same-workspace detail changed: %q", same)
	}

	shared := sharedRuntimeDetail(agent, wsB, "agent runtime is offline")
	if !strings.Contains(shared, "agent runtime is offline") ||
		!strings.Contains(shared, "workspace it belongs to") {
		t.Fatalf("shared detail must keep the cause and add the attribution: %q", shared)
	}

	empty := sharedRuntimeDetail(agent, wsB, "")
	if !strings.Contains(empty, "workspace it belongs to") {
		t.Fatalf("empty detail must still explain the attribution: %q", empty)
	}
}
