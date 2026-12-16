package service

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// failingResolver records whether it was consulted. by AI.Coding
type failingResolver struct {
	called bool
}

func (f *failingResolver) BuildTaskOverlay(context.Context, pgtype.UUID, db.Agent) (*variables.Overlay, []variables.AuditUse, error) {
	f.called = true
	return nil, nil, &variables.MissingVariableError{Missing: []string{"GITLAB_TOKEN"}}
}

// An unattributed run (squad leader, autopilot schedule) has no member whose
// values to inject, so the resolver must not be consulted at all: the run is
// neither injected nor blocked, and fails at runtime instead (spec S-14).
func TestBuildVariableOverlaySkipsUnattributedRun(t *testing.T) {
	resolver := &failingResolver{}
	svc := &TaskService{VariableResolver: resolver}

	sealed, uses, err := svc.buildVariableOverlay(context.Background(), pgtype.UUID{}, db.Agent{
		Instructions: "deploy with $GITLAB_TOKEN",
	})
	if err != nil {
		t.Fatalf("unattributed run must not be blocked: %v", err)
	}
	if sealed != nil || uses != nil {
		t.Fatalf("unattributed run must not be injected: sealed=%v uses=%v", sealed, uses)
	}
	if resolver.called {
		t.Fatal("resolver was consulted for an unattributed run")
	}
}

// An attributed run still fails closed when a referenced value is missing.
func TestBuildVariableOverlayFailsClosedWhenAttributed(t *testing.T) {
	resolver := &failingResolver{}
	svc := &TaskService{VariableResolver: resolver}

	_, _, err := svc.buildVariableOverlay(context.Background(), pgtype.UUID{
		Bytes: [16]byte{1}, Valid: true,
	}, db.Agent{})
	if err == nil {
		t.Fatal("attributed run with a missing value must be refused")
	}
	var missing *variables.MissingVariableError
	if !errors.As(err, &missing) {
		t.Fatalf("err = %v, want MissingVariableError", err)
	}
}
