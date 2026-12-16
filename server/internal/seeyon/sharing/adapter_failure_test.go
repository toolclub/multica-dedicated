// 准入适配的失败注入：策略/共享记录读不到时 fail-closed（拒绝 + 错误），
// 入口侧宁可少一次调用也不能把凭据发出去。 by AI.Coding
package sharing

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type failingDBTX struct{}

var errInjectedDB = errors.New("injected: database unreachable")

func (failingDBTX) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errInjectedDB
}

func (failingDBTX) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errInjectedDB
}

func (failingDBTX) QueryRow(context.Context, string, ...any) pgx.Row {
	return failingRow{}
}

type failingRow struct{}

func (failingRow) Scan(...any) error { return errInjectedDB }

func failingAdapter() *Adapter {
	return &Adapter{Queries: db.New(failingDBTX{})}
}

func foreignTestAgent(t *testing.T) db.Agent {
	t.Helper()
	return db.Agent{
		ID:          adapterTestUUID(t, "33333333-3333-3333-3333-333333333333"),
		WorkspaceID: adapterTestUUID(t, "11111111-1111-1111-1111-111111111111"),
	}
}

// A workspace-policy read failure must deny (and report), not allow: an unknown
// policy is not permission to send someone's credentials to the publisher.
func TestOutcomeErrPolicyReadFailureDenies(t *testing.T) {
	outcome, err := failingAdapter().OutcomeErr(context.Background(), foreignTestAgent(t),
		"22222222-2222-2222-2222-222222222222", "user")
	if !errors.Is(err, errInjectedDB) {
		t.Fatalf("err = %v, want the injected failure", err)
	}
	if outcome.Allowed {
		t.Fatal("a failed policy read must deny the call")
	}
}

// The HTTP-facing wrapper drops the error but keeps the denial.
func TestOutcomePolicyReadFailureDenies(t *testing.T) {
	outcome := failingAdapter().Outcome(context.Background(), foreignTestAgent(t),
		"22222222-2222-2222-2222-222222222222", "user")
	if outcome.Allowed {
		t.Fatal("Outcome must deny when the policy cannot be read")
	}
}

// The service-layer single call also fails closed.
func TestAdmitCrossWorkspaceCallerReadFailureDenies(t *testing.T) {
	allowed, err := failingAdapter().AdmitCrossWorkspaceCaller(context.Background(), foreignTestAgent(t),
		"22222222-2222-2222-2222-222222222222", "user")
	if !errors.Is(err, errInjectedDB) {
		t.Fatalf("err = %v, want the injected failure", err)
	}
	if allowed {
		t.Fatal("a failed read must not admit the caller")
	}
}

// An archived shared agent is denied before any read.
func TestAdmitCrossWorkspaceCallerArchivedDenies(t *testing.T) {
	agent := foreignTestAgent(t)
	agent.ArchivedAt = pgtype.Timestamptz{Valid: true}
	allowed, err := (&Adapter{}).AdmitCrossWorkspaceCaller(context.Background(), agent,
		"22222222-2222-2222-2222-222222222222", "user")
	if err != nil || allowed {
		t.Fatalf("allowed=%v err=%v, want archived denial", allowed, err)
	}
}
