// 准入适配的错误语义：没有共享记录是一个事实，不是一次读失败。 by AI.Coding
package sharing

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func adapterTestUUID(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	parsed, err := util.ParseUUID(raw)
	if err != nil {
		t.Fatalf("parse uuid %q: %v", raw, err)
	}
	return parsed
}

// A nil adapter degrades to the pure decision without touching a query handle.
// An empty caller workspace carries no foreign-agent context, so the decision is
// "no share" rather than a panic or an error.
func TestOutcomeErrWithoutQueries(t *testing.T) {
	var adapter *Adapter
	outcome, err := adapter.OutcomeErr(context.Background(), db.Agent{}, "", "")
	if err != nil {
		t.Fatalf("nil adapter must not error: %v", err)
	}
	if outcome.Allowed || outcome.Reason != ReasonShareMissing {
		t.Fatalf("outcome = %+v, want share_missing", outcome)
	}
}

// With a caller workspace but no handle, the fact assembly cannot run; the
// decision is still "no share" (denied) rather than an error, matching the
// HTTP adapter's degraded mode.
func TestOutcomeErrNilQueriesIsNoShareNotAnError(t *testing.T) {
	var adapter *Adapter
	agent := db.Agent{WorkspaceID: adapterTestUUID(t, "11111111-1111-1111-1111-111111111111")}
	outcome, err := adapter.OutcomeErr(context.Background(), agent, "22222222-2222-2222-2222-222222222222", "user")
	if err != nil {
		t.Fatalf("nil queries must not error: %v", err)
	}
	if outcome.Allowed || outcome.Reason != ReasonShareMissing {
		t.Fatalf("outcome = %+v, want share_missing", outcome)
	}
}

// Outcome keeps the HTTP contract: it ignores the error carrier so a read
// failure cannot turn into a different verdict than it had before.
func TestOutcomeMatchesOutcomeErrVerdict(t *testing.T) {
	var adapter *Adapter
	agent := db.Agent{WorkspaceID: adapterTestUUID(t, "11111111-1111-1111-1111-111111111111")}
	errOutcome, _ := adapter.OutcomeErr(context.Background(), agent, "22222222-2222-2222-2222-222222222222", "user")
	plain := adapter.Outcome(context.Background(), agent, "22222222-2222-2222-2222-222222222222", "user")
	if plain.Allowed != errOutcome.Allowed || plain.Reason != errOutcome.Reason ||
		plain.MemberVisible != errOutcome.MemberVisible || plain.PreciseReason != errOutcome.PreciseReason {
		t.Fatalf("Outcome = %+v, OutcomeErr = %+v", plain, errOutcome)
	}
}
