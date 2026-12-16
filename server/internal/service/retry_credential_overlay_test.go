package service

import (
	"context"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// retryOverlayResolver is a VariableResolver + sealer + reference reporter used
// by the retry fail-closed tests. It never touches the database.
type retryOverlayResolver struct {
	refs    []string
	overlay *variables.Overlay
	err     error
}

func (r *retryOverlayResolver) BuildTaskOverlay(context.Context, pgtype.UUID, db.Agent) (*variables.Overlay, []variables.AuditUse, error) {
	if r.err != nil {
		return nil, nil, r.err
	}
	return r.overlay, nil, nil
}

func (r *retryOverlayResolver) SealOverlay(o *variables.Overlay) ([]byte, error) {
	if o == nil {
		return nil, nil
	}
	return []byte(`{"credentials":{"sealed":"1"}}`), nil
}

func (r *retryOverlayResolver) EffectiveRefs(context.Context, agentsecret.Settings) ([]string, error) {
	return r.refs, nil
}

func validUser() pgtype.UUID {
	return pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
}

// An automatic retry inherits the parent's sealed overlay: same originator,
// same continuation (spec CB-2). The parent row was read BEFORE the failure
// transaction clears it.
func TestInheritRetryCredentialOverlayInherits(t *testing.T) {
	sealed := []byte(`{"credentials":{"TOKEN":"ciphertext"}}`)
	svc := &TaskService{VariableResolver: &retryOverlayResolver{refs: []string{"TOKEN"}}}
	got, _, ok := svc.inheritRetryCredentialOverlay(context.Background(), db.AgentTaskQueue{
		OriginatorUserID:         validUser(),
		RuntimeCredentialOverlay: sealed,
	}, db.Agent{})
	if !ok {
		t.Fatal("inheritance must keep the retry")
	}
	if string(got) != string(sealed) {
		t.Fatalf("overlay = %s, want the parent's sealed bytes", got)
	}
}

// A parent without an overlay whose agent references a variable fails CLOSED:
// the retry is not created rather than downgraded into a literal-$NAME run.
func TestInheritRetryCredentialOverlayRefusesVariableDowngrade(t *testing.T) {
	svc := &TaskService{VariableResolver: &retryOverlayResolver{refs: []string{"TOKEN"}}}
	if _, _, ok := svc.inheritRetryCredentialOverlay(context.Background(), db.AgentTaskQueue{
		OriginatorUserID: validUser(),
	}, db.Agent{}); ok {
		t.Fatal("retry must be refused when the agent references variables and the parent has no overlay")
	}
}

// An agent that references nothing keeps the historical behaviour: no overlay,
// no refusal.
func TestInheritRetryCredentialOverlayAllowsNoReferences(t *testing.T) {
	svc := &TaskService{VariableResolver: &retryOverlayResolver{}}
	if _, _, ok := svc.inheritRetryCredentialOverlay(context.Background(), db.AgentTaskQueue{
		OriginatorUserID: validUser(),
	}, db.Agent{}); !ok {
		t.Fatal("retry must be allowed when the agent references nothing")
	}
}

// An unattributed run (squad leader / autopilot schedule) never injects values,
// so an empty overlay is its normal shape, not a downgrade (spec S-14).
func TestInheritRetryCredentialOverlayUnattributed(t *testing.T) {
	svc := &TaskService{VariableResolver: &retryOverlayResolver{refs: []string{"TOKEN"}}}
	if _, _, ok := svc.inheritRetryCredentialOverlay(context.Background(), db.AgentTaskQueue{}, db.Agent{}); !ok {
		t.Fatal("an unattributed parent must not make the retry fail-closed")
	}
}

// The sweeper recovers an ALREADY-terminal task, whose sealed overlay the
// terminal-state trigger has cleared. It must re-resolve the same originator.
func TestReconstitutedRetryCredentialOverlayResolvesSameOriginator(t *testing.T) {
	svc := &TaskService{VariableResolver: &retryOverlayResolver{
		refs:    []string{"TOKEN"},
		overlay: &variables.Overlay{Credentials: map[string]string{"TOKEN": "value"}},
	}}
	got, _, ok := svc.reconstitutedRetryCredentialOverlay(context.Background(), db.AgentTaskQueue{
		OriginatorUserID: validUser(),
	}, db.Agent{})
	if !ok || len(got) == 0 {
		t.Fatalf("re-assembly must produce a sealed overlay (ok=%v len=%d)", ok, len(got))
	}
}

// A variable refusal (deleted / expired / unreadable) on the sweeper path also
// refuses the retry instead of running without the credential.
func TestReconstitutedRetryCredentialOverlayRefusesMissingVariable(t *testing.T) {
	svc := &TaskService{VariableResolver: &retryOverlayResolver{
		refs: []string{"TOKEN"},
		err:  &variables.MissingVariableError{Missing: []string{"TOKEN"}},
	}}
	if _, _, ok := svc.reconstitutedRetryCredentialOverlay(context.Background(), db.AgentTaskQueue{
		OriginatorUserID: validUser(),
	}, db.Agent{}); ok {
		t.Fatal("retry must be refused when the originator's variable is gone")
	}
}

// A manual quick-create retry is a NEW run by the retrying member (spec CB-2):
// the credentials are re-assembled for that person rather than inherited from
// the failed attempt, and a missing value refuses the retry instead of running
// without it.
func TestManualSourceContextRetryAssemblesCredentialsForRetrier(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceID, userID, agentID, sourceIssueID := seedAttributionFixture(t, pool)
	workspaceUUID := util.MustParseUUID(workspaceID)
	userUUID := util.MustParseUUID(userID)

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("random key: %v", err)
	}
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	vars := &variables.Service{Queries: q, Box: box}

	if _, err := pool.Exec(ctx,
		`UPDATE agent SET instructions = 'retry with $RETRY_TOKEN' WHERE id = $1`, agentID); err != nil {
		t.Fatalf("set agent instructions: %v", err)
	}
	if _, err := vars.SetVariable(ctx, userUUID, "RETRY_TOKEN", "retry-secret", nil, userUUID); err != nil {
		t.Fatalf("set variable: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM user_variable WHERE user_id = $1`, userUUID)
	})

	seedFailedQuickCreate := func(prompt string) (parentID pgtype.UUID, contextID string) {
		return seedFailedSourceContextQuickCreate(t, pool, workspaceID, userID, agentID, sourceIssueID, prompt)
	}

	svc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New(), VariableResolver: vars}

	parentID, _ := seedFailedQuickCreate("retry with credentials")
	child, reterr := svc.RetrySourceContextQuickCreate(ctx, workspaceUUID, userUUID, parentID,
		func(db.Agent) bool { return true })
	if reterr != nil {
		t.Fatalf("manual retry: %v", reterr)
	}
	if len(child.RuntimeCredentialOverlay) == 0 {
		t.Fatal("manual retry child has no credential overlay")
	}
	creds, oerr := vars.OpenOverlay(child.RuntimeCredentialOverlay)
	if oerr != nil {
		t.Fatalf("open child overlay: %v", oerr)
	}
	if creds["RETRY_TOKEN"] != "retry-secret" {
		t.Fatalf("retry credentials = %v, want the retrying member's value", creds)
	}

	// Fail-closed: with the value gone, the retry is refused and no child exists.
	if err := vars.RevokeVariable(ctx, userUUID, "RETRY_TOKEN"); err != nil {
		t.Fatalf("revoke variable: %v", err)
	}
	blockedParent, _ := seedFailedQuickCreate("retry without credentials")
	if _, berr := svc.RetrySourceContextQuickCreate(ctx, workspaceUUID, userUUID, blockedParent,
		func(db.Agent) bool { return true }); !errors.As(berr, new(*variables.MissingVariableError)) {
		t.Fatalf("retry without the variable error = %v, want MissingVariableError", berr)
	}
	var children int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM agent_task_queue WHERE rerun_of_task_id = $1`, blockedParent).Scan(&children); err != nil {
		t.Fatalf("count retry children: %v", err)
	}
	if children != 0 {
		t.Fatalf("refused retry created %d children", children)
	}
}
