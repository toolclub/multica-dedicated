package handler

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// quickCreateFencePayload builds the typed context a quick-create task carries:
// the run belongs to workspaceID while agent and runtime stay with the publisher.
func quickCreateFencePayload(t *testing.T, workspaceID string) []byte {
	t.Helper()
	payload, err := json.Marshal(map[string]string{
		"type":         "quick_create",
		"workspace_id": workspaceID,
		"prompt":       "fence the run workspace",
	})
	if err != nil {
		t.Fatalf("marshal quick-create context: %v", err)
	}
	return payload
}

func enqueueQuickCreateForFence(ctx context.Context, q *db.Queries, agentID, runtimeID string, payload []byte) error {
	_, err := q.CreateQuickCreateTask(ctx, db.CreateQuickCreateTaskParams{
		AgentID:           parseUUID(agentID),
		RuntimeID:         parseUUID(runtimeID),
		Priority:          0,
		Context:           payload,
		OriginatorUserID:  parseUUID(testUserID),
		AccountableUserID: parseUUID(testUserID),
	})
	return err
}

// A shared agent's quick-create run belongs to the workspace that asked for it
// while its agent and runtime stay with the publisher, so the three-owner fence
// never locks the receiving workspace. Without the run workspace in the fence,
// this enqueue sails past a teardown holding that workspace row and commits a
// task under a workspace that is about to disappear.
func TestTaskWriteFence_BlocksOnRunWorkspaceLock(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	f := newWorkspaceDeletePathFixture(t, "runwslock")
	payload := quickCreateFencePayload(t, f.victimID)

	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer holder.Rollback(ctx)
	// Exactly what LockWorkspaceForDelete does, and nothing else: no agent,
	// issue or runtime row inside the victim workspace is locked here.
	if _, err := holder.Exec(ctx, `SELECT id FROM workspace WHERE id = $1 FOR UPDATE`, f.victimID); err != nil {
		t.Fatalf("lock workspace row: %v", err)
	}

	writer, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin writer: %v", err)
	}
	defer writer.Rollback(ctx)
	if _, err := writer.Exec(ctx, "SET LOCAL lock_timeout = 50"); err != nil {
		t.Fatalf("set lock_timeout: %v", err)
	}
	err = enqueueQuickCreateForFence(ctx, testHandler.Queries.WithTx(writer), f.neighbourAgent, f.neighbourRuntime, payload)
	var pgErr *pgconn.PgError
	if err == nil || !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("quick-create enqueue into a workspace being deleted: got %v, want lock_not_available (55P03)", err)
	}
}

// The other half of the contract: once the teardown has committed, the same
// enqueue must write nothing rather than file a run under a workspace that no
// longer exists.
func TestTaskWriteFence_RefusesWhenRunWorkspaceIsGone(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	f := newWorkspaceDeletePathFixture(t, "runwsgone")
	payload := quickCreateFencePayload(t, f.victimID)

	if _, err := testPool.Exec(ctx, `DELETE FROM workspace WHERE id = $1`, f.victimID); err != nil {
		t.Fatalf("delete victim workspace: %v", err)
	}

	err := enqueueQuickCreateForFence(ctx, testHandler.Queries, f.neighbourAgent, f.neighbourRuntime, payload)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("quick-create enqueue into a deleted workspace: got %v, want no row (pgx.ErrNoRows)", err)
	}
}
