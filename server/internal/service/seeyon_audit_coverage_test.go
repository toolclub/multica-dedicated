// Audit coverage for retry paths (sub-requirement 11, AU-1/AC2).
package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// seedFailedSourceContextQuickCreate stages a failed issue-less quick-create
// with the pending source context the manual retry path requires.
func seedFailedSourceContextQuickCreate(t *testing.T, pool *pgxpool.Pool, workspaceID, userID, agentID, sourceIssueID, prompt string) (pgtype.UUID, string) {
	t.Helper()
	ctx := context.Background()
	contextIDUUID := dbid.NewV7()
	contextID := util.UUIDToString(contextIDUUID)
	payload, err := json.Marshal(QuickCreateContext{
		Type: QuickCreateContextType, Prompt: prompt, RequesterID: userID,
		WorkspaceID: workspaceID, SourceContextID: contextID,
	})
	if err != nil {
		t.Fatalf("marshal quick-create context: %v", err)
	}
	var runtimeID string
	if err := pool.QueryRow(ctx, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&runtimeID); err != nil {
		t.Fatalf("load fixture runtime: %v", err)
	}
	var parentID pgtype.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, status, priority, context,
			originator_user_id, accountable_user_id
		) VALUES ($1, $2, 'failed', 0, $3, $4, $4)
		RETURNING id
	`, agentID, runtimeID, payload, userID).Scan(&parentID); err != nil {
		t.Fatalf("insert failed source-context task: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO issue_source_context (
			id, workspace_id, origin_task_id, source_issue_id, anchor_comment_id,
			captured_by_user_id, snapshot_version, snapshot, capture_digest, state
		) VALUES ($1, $2, $3, $4, gen_random_uuid(), $5, 1, '{}'::jsonb, 'digest', 'pending')
	`, contextID, workspaceID, parentID, sourceIssueID, userID); err != nil {
		t.Fatalf("insert pending context: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM issue_source_context WHERE id = $1`, contextID)
		pool.Exec(context.Background(), `DELETE FROM task_variable_use WHERE task_id IN (SELECT id FROM agent_task_queue WHERE rerun_of_task_id = $1 OR id = $1)`, parentID)
		pool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE rerun_of_task_id = $1 OR id = $1`, parentID)
	})
	return parentID, contextID
}

// newAuditVariables wires a real variables service over the test database.
func newAuditVariables(t *testing.T, pool *pgxpool.Pool) *variables.Service {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("random key: %v", err)
	}
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	return &variables.Service{Queries: db.New(pool), Box: box}
}

// AC2: a manual quick-create retry re-assembles the retrying member's values
// and the audit row lands in the same transaction as the child task.
func TestAuditCoverageAC2ManualQuickCreateRetryWritesAudit(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceID, userID, agentID, sourceIssueID := seedAttributionFixture(t, pool)
	workspaceUUID := util.MustParseUUID(workspaceID)
	userUUID := util.MustParseUUID(userID)
	vars := newAuditVariables(t, pool)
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

	svc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New(), VariableResolver: vars}
	parentID, _ := seedFailedSourceContextQuickCreate(t, pool, workspaceID, userID, agentID, sourceIssueID, "retry with credentials")
	child, err := svc.RetrySourceContextQuickCreate(ctx, workspaceUUID, userUUID, parentID,
		func(db.Agent) bool { return true })
	if err != nil {
		t.Fatalf("manual retry: %v", err)
	}

	creds, err := vars.OpenOverlay(child.RuntimeCredentialOverlay)
	if err != nil {
		t.Fatalf("open child overlay: %v", err)
	}
	if creds["RETRY_TOKEN"] != "retry-secret" {
		t.Fatalf("retry credentials = %v, want the retrying member's value", creds)
	}

	rows, err := q.ListTaskVariableUses(ctx, child.ID)
	if err != nil {
		t.Fatalf("load child audit rows: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "RETRY_TOKEN" || rows[0].UserID != userUUID {
		t.Fatalf("retry audit rows = %+v, want one RETRY_TOKEN row for %s", rows, userID)
	}
}
