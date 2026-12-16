package executionlease

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type leaseFixture struct {
	*testutil.Fixture
	q                  *db.Queries
	runtimeID, agentID string
	epoch              pgtype.UUID
}

type pausedExpiryQuery struct {
	db.DBTX
	key    int64
	paused atomic.Bool
}

func (p *pausedExpiryQuery) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.HasPrefix(sql, "-- name: SeeyonLockExpiredExecutionLeaseTask ") && p.paused.CompareAndSwap(false, true) {
		// Hold the statement after its READ COMMITTED snapshot was taken, but
		// before the task row is locked. A concurrent renewal can then commit.
		sql = strings.Replace(sql, "SELECT t.id,", fmt.Sprintf("WITH observation_pause AS MATERIALIZED (SELECT pg_advisory_xact_lock(%d)) SELECT t.id,", p.key), 1)
		sql = strings.Replace(sql, "FROM agent_task_queue t", "FROM observation_pause CROSS JOIN agent_task_queue t", 1)
	}
	return p.DBTX.QueryRow(ctx, sql, args...)
}

func TestExpiredStatementSnapshotCannotCancelConcurrentRenewal(t *testing.T) {
	f := setupLease(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	task := f.task(t, "running")
	candidate := f.overdue(t, task)
	blocker, err := f.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Release()
	key := time.Now().UnixNano()
	if _, err := blocker.Exec(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		t.Fatal(err)
	}
	defer blocker.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", key)
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := LockExpired(ctx, db.New(&pausedExpiryQuery{DBTX: tx, key: key}), candidate)
		done <- err
	}()
	for {
		select {
		case err := <-done:
			t.Fatalf("expiry query did not pause: %v", err)
		default:
		}
		var waiting bool
		if err := f.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid=$1 AND wait_event='advisory')", tx.Conn().PgConn().PID()).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := Renew(ctx, f.q, task, f.epoch); err != nil {
		t.Fatal(err)
	}
	if _, err := blocker.Exec(ctx, "SELECT pg_advisory_unlock($1)", key); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("statement snapshot authorized cancellation after a successful concurrent renewal: %v", err)
	}
}

func setupLease(t *testing.T) *leaseFixture {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL required for isolated lease integration tests")
	}
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())
	f.UserID = f.User(t, "Lease user", "lease"+suffix+"@test.invalid")
	f.WorkspaceID = f.Workspace(t, "Lease workspace", "lease"+suffix)
	runtimeID := f.Runtime(t, "Shared lease runtime")
	agentID := f.Agent(t, "Lease agent", runtimeID)
	f.Cleanup(t, "DELETE FROM seeyon_execution_lease WHERE workspace_id=$1", f.WorkspaceID)
	return &leaseFixture{Fixture: f, q: db.New(pool), runtimeID: runtimeID, agentID: agentID, epoch: util.MustParseUUID("f22c66a3-f459-4d65-928e-a6697e81ef65")}
}

func (f *leaseFixture) task(t *testing.T, status string) db.AgentTaskQueue {
	t.Helper()
	id := f.Task(t, f.agentID, testutil.Cols{
		"workspace_id": f.WorkspaceID, "runtime_id": f.runtimeID, "status": status,
		"dispatched_at": testutil.Raw("now() - interval '5 minutes'"),
		"started_at":    testutil.Raw("now() - interval '5 minutes'"),
	})
	task, err := f.q.GetAgentTask(context.Background(), util.MustParseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func (f *leaseFixture) overdue(t *testing.T, task db.AgentTaskQueue) Candidate {
	t.Helper()
	if err := Renew(context.Background(), f.q, task, f.epoch); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE seeyon_execution_lease SET expires_at=now()-interval '4 minutes',first_expired_at=now()-interval '3 minutes' WHERE workspace_id=$1 AND task_id=$2", f.WorkspaceID, task.ID)
	return Candidate{Task: task, Epoch: f.epoch}
}

func (f *leaseFixture) lease(t *testing.T, task db.AgentTaskQueue) db.SeeyonExecutionLease {
	t.Helper()
	row, err := f.q.SeeyonGetExecutionLease(context.Background(), db.SeeyonGetExecutionLeaseParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestRenewLeaseIsPerDispatchAndRejectsTerminalOrWrongIdentity(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	task := f.task(t, "running")
	if err := Renew(ctx, f.q, task, f.epoch); err != nil {
		t.Fatal(err)
	}
	row := f.lease(t, task)
	if row.State != "active" || row.AuthorizationEpoch != f.epoch || !row.RenewedAt.Valid || row.FirstExpiredAt.Valid {
		t.Fatalf("lease=%+v", row)
	}
	if ttl := row.ExpiresAt.Time.Sub(row.RenewedAt.Time); ttl < 14*time.Second || ttl > 16*time.Second {
		t.Fatalf("DB-generated TTL=%s", ttl)
	}
	for _, tc := range []struct {
		name   string
		change func(*db.AgentTaskQueue)
	}{
		{"workspace", func(t *db.AgentTaskQueue) { t.WorkspaceID = util.MustParseUUID("0dac7220-6d16-4299-b29a-3e189c3325ed") }},
		{"runtime", func(t *db.AgentTaskQueue) { t.RuntimeID = util.MustParseUUID("0dac7220-6d16-4299-b29a-3e189c3325ed") }},
		{"dispatch", func(t *db.AgentTaskQueue) { t.DispatchedAt.Time = t.DispatchedAt.Time.Add(time.Second) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copy := task
			tc.change(&copy)
			if err := Renew(ctx, f.q, copy, f.epoch); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("wrong identity err=%v", err)
			}
		})
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task.ID)
	if err := Renew(ctx, f.q, task, f.epoch); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("terminal renewal=%v", err)
	}
}

func TestRenewDuringSharedRecoveryObservationClearsPendingExpiry(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	task := f.task(t, "running")
	if err := Renew(ctx, f.q, task, f.epoch); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE seeyon_execution_lease SET expires_at=now()-interval '30 seconds' WHERE task_id=$1", task.ID)
	store := Store{Q: f.q}
	for i := 0; i < 2; i++ {
		c, err := store.ObserveExpired(ctx, 10)
		if err != nil || len(c) != 0 {
			t.Fatalf("round %d: candidates=%v err=%v", i, c, err)
		}
	}
	first := f.lease(t, task).FirstExpiredAt
	if !first.Valid {
		t.Fatal("missing first shared observation")
	}
	if _, err := store.ObserveExpired(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if next := f.lease(t, task).FirstExpiredAt; !next.Time.Equal(first.Time) {
		t.Fatal("another replica/reset extended shared recovery grace")
	}
	if err := Renew(ctx, f.q, task, f.epoch); err != nil {
		t.Fatal(err)
	}
	if f.lease(t, task).FirstExpiredAt.Valid {
		t.Fatal("healthy renewal retained stale observation")
	}
}

func TestRuntimeHeartbeatDoesNotHideOneExpiredRun(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	expired := f.task(t, "running")
	healthy := f.task(t, "running")
	f.overdue(t, expired)
	if err := Renew(ctx, f.q, healthy, f.epoch); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_runtime SET status='online',last_seen_at=now() WHERE id=$1", f.runtimeID)
	got, err := (Store{Q: f.q}).ObserveExpired(ctx, 10)
	if err != nil || len(got) != 1 || got[0].Task.ID != expired.ID {
		t.Fatalf("expired candidates=%v err=%v", got, err)
	}
}

func TestLegacyBootstrapIsBoundedAndDoesNotTouchPreparingOrQueuedRuns(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		f.task(t, "running")
	}
	for _, status := range []string{"queued", "dispatched", "waiting_local_directory"} {
		task := f.task(t, status)
		t.Cleanup(func() {
			_, _ = f.Pool.Exec(context.Background(), "DELETE FROM seeyon_execution_lease WHERE task_id=$1", task.ID)
		})
	}
	got, err := (Store{Q: f.q}).ObserveExpired(ctx, 2)
	if err != nil || len(got) != 0 {
		t.Fatalf("legacy prematurely eligible=%v err=%v", got, err)
	}
	var count int
	f.QueryRow(t, "SELECT count(*) FROM seeyon_execution_lease WHERE workspace_id=$1", f.WorkspaceID).Scan(&count)
	if count != 2 {
		t.Fatalf("bootstrap limit count=%d", count)
	}
	f.QueryRow(t, "SELECT count(*) FROM seeyon_execution_lease l JOIN agent_task_queue t ON t.id=l.task_id WHERE l.workspace_id=$1 AND (t.status<>'running' OR l.renewed_at IS NOT NULL OR l.first_expired_at<now()-interval '10 seconds')", f.WorkspaceID).Scan(&count)
	if count != 0 {
		t.Fatalf("unsafe legacy observation count=%d", count)
	}
}

func TestExpiredLockSkipsContendedRunAndRejectsStaleScanAfterRenew(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	task := f.task(t, "running")
	candidate := f.overdue(t, task)
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := db.New(tx).SeeyonLockExecutionLeaseTask(ctx, db.SeeyonLockExecutionLeaseTaskParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
	other, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockExpired(ctx, db.New(other), candidate); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("contended lock=%v", err)
	}
	other.Rollback(ctx)
	tx.Rollback(ctx)
	if err := Renew(ctx, f.q, task, f.epoch); err != nil {
		t.Fatal(err)
	}
	after, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer after.Rollback(ctx)
	if _, err := LockExpired(ctx, db.New(after), candidate); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stale scan survived renewal: %v", err)
	}
}

func TestPendingStopBarrierRequiresExactReceiptAndPreservesNativeRun(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	issue := f.Issue(t, "Lease issue")
	task := f.task(t, "running")
	f.Exec(t, "UPDATE agent_task_queue SET issue_id=$2 WHERE id=$1", task.ID, issue)
	task.IssueID = util.MustParseUUID(issue)
	candidate := f.overdue(t, task)
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	if _, err := LockExpired(ctx, q, candidate); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE agent_task_queue SET status='cancelled',failure_reason='ldap_execution_lease_lapsed' WHERE id=$1", task.ID); err != nil {
		t.Fatal(err)
	}
	if err := MarkStopPending(ctx, q, candidate); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	params := db.SeeyonHasExecutionLeaseConflictParams{WorkspaceID: task.WorkspaceID, TaskID: util.MustParseUUID("0dac7220-6d16-4299-b29a-3e189c3325ed"), AgentID: task.AgentID, IssueID: task.IssueID}
	if busy, err := f.q.SeeyonHasExecutionLeaseConflict(ctx, params); err != nil || !busy {
		t.Fatalf("no stop barrier busy=%v err=%v", busy, err)
	}
	wrong := task.DispatchedAt
	wrong.Time = wrong.Time.Add(time.Second)
	if err := f.q.SeeyonAcknowledgeExecutionStop(ctx, db.SeeyonAcknowledgeExecutionStopParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID, RuntimeID: task.RuntimeID, DispatchedAt: wrong}); err != nil {
		t.Fatal(err)
	}
	if row := f.lease(t, task); row.State != "stop_pending" {
		t.Fatalf("stale dispatch settled lease: %s", row.State)
	}
	if err := Renew(ctx, f.q, task, f.epoch); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stopped run renewed: %v", err)
	}
	if err := f.q.SeeyonAcknowledgeExecutionStop(ctx, db.SeeyonAcknowledgeExecutionStopParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID, RuntimeID: task.RuntimeID, DispatchedAt: task.DispatchedAt}); err != nil {
		t.Fatal(err)
	}
	if busy, err := f.q.SeeyonHasExecutionLeaseConflict(ctx, params); err != nil || busy {
		t.Fatalf("receipt did not clear barrier busy=%v err=%v", busy, err)
	}
	current, err := f.q.GetAgentTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Status != "cancelled" || !current.LdapStopAckAt.Valid {
		t.Fatalf("receipt lost native state: %+v", current)
	}
}

func TestReceiptBeforeFirstRenewalRecordsStopAndIsDispatchBound(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	task := f.task(t, "cancelled")
	if err := f.q.SeeyonAcknowledgeExecutionStop(ctx, db.SeeyonAcknowledgeExecutionStopParams{
		WorkspaceID: task.WorkspaceID, TaskID: task.ID, RuntimeID: task.RuntimeID, DispatchedAt: task.DispatchedAt,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := f.q.GetAgentTask(ctx, task.ID)
	if err != nil || !got.LdapStopAckAt.Valid {
		t.Fatalf("early genuine stop was lost: task=%+v err=%v", got, err)
	}
}

func TestTerminalRetirementNeverClearsPendingStopBarrier(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	completed := f.task(t, "running")
	f.overdue(t, completed)
	f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", completed.ID)
	pending := f.task(t, "running")
	candidate := f.overdue(t, pending)
	if err := MarkStopPending(ctx, f.q, candidate); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='cancelled',failure_reason='ldap_execution_lease_lapsed' WHERE id=$1", pending.ID)
	if _, err := f.q.SeeyonRetireTerminalExecutionLeases(ctx, LeaseBatchSize); err != nil {
		t.Fatal(err)
	}
	if got := f.lease(t, completed).State; got != "stopped" {
		t.Fatalf("old-client completed lease retained active state: %s", got)
	}
	if got := f.lease(t, pending).State; got != "stop_pending" {
		t.Fatalf("pending-stop barrier retired: %s", got)
	}
}

func TestExpiredCandidateCannotRestoreOrAcknowledgeRedispatchedTask(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	task := f.task(t, "running")
	candidate := f.overdue(t, task)
	if err := MarkStopPending(ctx, f.q, candidate); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='cancelled',failure_reason='ldap_execution_lease_lapsed',dispatched_at=dispatched_at+interval '1 second' WHERE id=$1", task.ID)
	if _, err := f.q.SeeyonRestoreLeaseStoppedRun(ctx, db.SeeyonRestoreLeaseStoppedRunParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID, RuntimeID: task.RuntimeID, DispatchedAt: task.DispatchedAt}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stale receipt restored new dispatch: %v", err)
	}
	if err := f.q.SeeyonAcknowledgeExecutionStop(ctx, db.SeeyonAcknowledgeExecutionStopParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID, RuntimeID: task.RuntimeID, DispatchedAt: task.DispatchedAt}); err != nil {
		t.Fatal(err)
	}
	got, err := f.q.GetAgentTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LdapStopAckAt.Valid {
		t.Fatal("stale dispatch acknowledged new run")
	}
}

func TestExecutionLeaseMigrationsUseSeparateConcurrentIndexes(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	conn, err := f.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	schema := fmt.Sprintf("lease_migration_%d", time.Now().UnixNano())
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.Exec(ctx, "SET search_path=public")
		_, _ = conn.Exec(ctx, "DROP TABLE IF EXISTS "+quoted+".seeyon_execution_lease")
		_, _ = conn.Exec(ctx, "DROP SCHEMA "+quoted)
	}()
	if _, err := conn.Exec(ctx, "SET search_path="+quoted); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"seeyon_044_execution_lease", "seeyon_045_execution_lease_expiry", "seeyon_046_execution_lease_pending", "seeyon_047_execution_lease_task"} {
		body, err := os.ReadFile("../../../migrations/" + file + ".up.sql")
		if err != nil {
			t.Fatal(err)
		}
		if file == "seeyon_044_execution_lease" {
			if strings.Contains(strings.ToUpper(string(body)), "PRIMARY KEY") {
				t.Fatal("table migration creates inline index")
			}
		} else if !strings.Contains(string(body), "INDEX CONCURRENTLY") || strings.Count(string(body), ";") != 1 {
			t.Fatalf("%s must contain single concurrent index", file)
		}
		if _, err := conn.Exec(ctx, string(body)); err != nil {
			t.Fatalf("apply %s: %v", file, err)
		}
	}
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_indexes WHERE schemaname=$1 AND tablename='seeyon_execution_lease'", schema).Scan(&count); err != nil || count != 3 {
		t.Fatalf("indexes=%d err=%v", count, err)
	}
	// Upserts must work on a genuinely fresh schema without an inline PK.
	for i := 0; i < 2; i++ {
		if _, err := conn.Exec(ctx, "INSERT INTO seeyon_execution_lease(task_id,workspace_id,runtime_id,dispatched_at,expires_at) VALUES($1,$2,$3,now(),now()) ON CONFLICT(task_id) DO UPDATE SET renewed_at=now()", f.epoch, util.MustParseUUID(f.WorkspaceID), util.MustParseUUID(f.runtimeID)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLateCompletionRestoreRequiresCurrentEpochButStopProofMaySettleRevokedRun(t *testing.T) {
	for _, tc := range []struct {
		name         string
		state        string
		allowRevoked bool
		wantRestore  bool
	}{
		{"active", "active", false, true},
		{"revoked_success", "disabled", false, false},
		{"revoked_stop_proof", "disabled", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupLease(t)
			ctx := context.Background()
			task := f.task(t, "running")
			f.Exec(t, "UPDATE agent_task_queue SET originator_user_id=$2,accountable_user_id=$2 WHERE id=$1", task.ID, f.UserID)
			f.InsertNoID(t, "ldap_user_binding", testutil.Cols{"directory_id": "lease-test", "subject_id": f.UserID, "user_id": f.UserID, "login_name": f.UserID, "state": tc.state, "epoch": f.epoch}, "user_id=$1", f.UserID)
			candidate := f.overdue(t, task)
			if err := MarkStopPending(ctx, f.q, candidate); err != nil {
				t.Fatal(err)
			}
			f.Exec(t, "UPDATE agent_task_queue SET status='cancelled',failure_reason='ldap_execution_lease_lapsed' WHERE id=$1", task.ID)
			_, err := f.q.SeeyonRestoreLeaseStoppedRun(ctx, db.SeeyonRestoreLeaseStoppedRunParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID, RuntimeID: task.RuntimeID, DispatchedAt: task.DispatchedAt, AuthorizationEpoch: f.epoch, AllowRevoked: tc.allowRevoked})
			if tc.wantRestore && err != nil || !tc.wantRestore && !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("restore=%v want success=%t", err, tc.wantRestore)
			}
		})
	}
}

func TestUserCancellationSuppressesRecoveryWithoutInventingStopReceipt(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	task := f.task(t, "running")
	candidate := f.overdue(t, task)
	if err := MarkStopPending(ctx, f.q, candidate); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='cancelled',failure_reason='ldap_execution_lease_lapsed' WHERE id=$1", task.ID)
	got, err := f.q.SeeyonCancelLeaseRecoveryByUser(ctx, db.SeeyonCancelLeaseRecoveryByUserParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID, CancelledByType: pgtype.Text{String: "member", Valid: true}, CancelledByID: util.MustParseUUID(f.UserID), CancelledByName: pgtype.Text{String: "Lease user", Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	if got.FailureReason.String != "ldap_execution_stopped" || got.CancelledByID != util.MustParseUUID(f.UserID) || got.LdapStopAckAt.Valid {
		t.Fatalf("user cancel=%+v", got)
	}
	if f.lease(t, task).State != "stop_pending" {
		t.Fatal("user cancellation removed stop barrier")
	}
	if _, err := f.q.SeeyonRestoreLeaseStoppedRun(ctx, db.SeeyonRestoreLeaseStoppedRunParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID, RuntimeID: task.RuntimeID, DispatchedAt: task.DispatchedAt, AuthorizationEpoch: f.epoch, AllowRevoked: true}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stop proof revived usercancelled recovery: %v", err)
	}
}

func TestExecutionLeaseConcurrentRenewalBurst(t *testing.T) {
	if os.Getenv("MULTICA_RUN_EXECUTION_LEASE_LOAD") != "1" {
		t.Skip("set MULTICA_RUN_EXECUTION_LEASE_LOAD=1 for the isolated 300-run renewal burst")
	}
	f := setupLease(t)
	ctx := context.Background()
	const total = 300
	tasks := make(chan db.AgentTaskQueue, total)
	for i := 0; i < total; i++ {
		tasks <- f.task(t, "running")
	}
	close(tasks)
	errors := make(chan error, total)
	started := time.Now()
	var workers sync.WaitGroup
	for i := 0; i < 20; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for task := range tasks {
				if err := Renew(ctx, f.q, task, f.epoch); err != nil {
					errors <- err
				}
			}
		}()
	}
	workers.Wait()
	close(errors)
	for err := range errors {
		t.Errorf("independent renewal failed: %v", err)
	}
	var count int
	f.QueryRow(t, "SELECT count(*) FROM seeyon_execution_lease WHERE workspace_id=$1 AND renewed_at IS NOT NULL AND state='active'", f.WorkspaceID).Scan(&count)
	if count != total {
		t.Fatalf("persisted renewals=%d, want %d", count, total)
	}
	t.Logf("persisted %d independent renewal records with 20 request workers in %s; this is a storage burst, not end-to-end production capacity", total, time.Since(started))
}

func TestDaemonRestartAcknowledgesPendingStopsAndOnlyRecoversInfrastructureLoss(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	lost := f.task(t, "running")
	userCancelled := f.task(t, "running")
	stale := f.task(t, "running")
	for _, task := range []db.AgentTaskQueue{lost, userCancelled, stale} {
		candidate := f.overdue(t, task)
		if err := MarkStopPending(ctx, f.q, candidate); err != nil {
			t.Fatal(err)
		}
		f.Exec(t, "UPDATE agent_task_queue SET status='cancelled',failure_reason='ldap_execution_lease_lapsed' WHERE id=$1", task.ID)
	}
	f.Exec(t, "UPDATE agent_task_queue SET failure_reason='ldap_execution_stopped',error='Recovery cancelled by user' WHERE id=$1", userCancelled.ID)
	f.Exec(t, "UPDATE agent_task_queue SET dispatched_at=dispatched_at+interval '1 second' WHERE id=$1", stale.ID)
	other := util.MustParseUUID("0dac7220-6d16-4299-b29a-3e189c3325ed")
	for _, ids := range [][2]pgtype.UUID{{other, lost.RuntimeID}, {lost.WorkspaceID, other}} {
		if got, err := RecoverStopped(ctx, f.q, ids[0], ids[1]); err != nil || len(got) != 0 {
			t.Fatalf("foreign recovery rows=%v err=%v", got, err)
		}
	}
	rows, err := RecoverStopped(ctx, f.q, lost.WorkspaceID, lost.RuntimeID)
	if err != nil || len(rows) != 1 || rows[0].ID != lost.ID {
		t.Fatalf("recovered rows=%v err=%v", rows, err)
	}
	if rows[0].Status != "failed" || rows[0].FailureReason.String != FailureLeaseLapsed || !rows[0].LdapStopAckAt.Valid {
		t.Fatalf("lost run not recoverable after restartproof: %+v", rows[0])
	}
	user, err := f.q.GetAgentTask(ctx, userCancelled.ID)
	if err != nil {
		t.Fatal(err)
	}
	if user.Status != "cancelled" || !user.LdapStopAckAt.Valid || user.FailureReason.String != "ldap_execution_stopped" {
		t.Fatalf("user cancellation was revived: %+v", user)
	}
	if f.lease(t, lost).State != "stopped" || f.lease(t, userCancelled).State != "stopped" {
		t.Fatal("restart proof did not settle original barriers")
	}
	if f.lease(t, stale).State != "stop_pending" {
		t.Fatal("restart acknowledged a mismatched new dispatch")
	}
	if again, err := RecoverStopped(ctx, f.q, lost.WorkspaceID, lost.RuntimeID); err != nil || len(again) != 0 {
		t.Fatalf("replayed restart recovery=%v err=%v", again, err)
	}
}

func TestRuntimeOwnerRestartRecoversSharedAgentRunInReceivingWorkspace(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	receiver := f.Workspace(t, "Lease receiver", fmt.Sprintf("lease_receiver_%d", time.Now().UnixNano()))
	f.Insert(t, "agent_workspace_share", testutil.Cols{"agent_id": f.agentID, "workspace_id": receiver, "created_by": f.UserID})
	task := f.task(t, "running")
	f.Exec(t, "UPDATE agent_task_queue SET workspace_id=$2 WHERE id=$1", task.ID, receiver)
	task.WorkspaceID = util.MustParseUUID(receiver)
	f.Cleanup(t, "DELETE FROM seeyon_execution_lease WHERE workspace_id=$1", receiver)
	candidate := f.overdue(t, task)
	if err := MarkStopPending(ctx, f.q, candidate); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='cancelled',failure_reason='ldap_execution_lease_lapsed' WHERE id=$1", task.ID)
	if rows, err := RecoverStopped(ctx, f.q, task.WorkspaceID, task.RuntimeID); err != nil || len(rows) != 0 {
		t.Fatalf("receiver cannot impersonate runtime owner: rows=%v err=%v", rows, err)
	}
	rows, err := RecoverStopped(ctx, f.q, util.MustParseUUID(f.WorkspaceID), task.RuntimeID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("publisher restart did not find receiving-workspace run: rows=%v err=%v", rows, err)
	}
	if rows[0].ID != task.ID || rows[0].WorkspaceID != task.WorkspaceID || !rows[0].LdapStopAckAt.Valid {
		t.Fatalf("recovery changed run workspace or lost proof: %+v", rows[0])
	}
}

func TestReceiptAuthorizationLocksCurrentBindingThroughTransaction(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	task := f.task(t, "running")
	f.Exec(t, "UPDATE agent_task_queue SET originator_user_id=$2,accountable_user_id=$2 WHERE id=$1", task.ID, f.UserID)
	f.InsertNoID(t, "ldap_user_binding", testutil.Cols{"directory_id": "lease-test", "subject_id": f.UserID, "user_id": f.UserID, "login_name": f.UserID, "epoch": f.epoch}, "user_id=$1", f.UserID)
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := db.New(tx).SeeyonLockReceiptAuthorization(ctx, db.SeeyonLockReceiptAuthorizationParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID, AuthorizationEpoch: f.epoch}); err != nil {
		t.Fatal(err)
	}
	other, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Rollback(ctx)
	if _, err := other.Exec(ctx, "SET LOCAL lock_timeout='50ms'"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(ctx, "UPDATE ldap_user_binding SET state='disabled' WHERE user_id=$1", f.UserID); err == nil {
		t.Fatal("revocation bypassed terminal receipt identity lock")
	}
	other.Rollback(ctx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE ldap_user_binding SET state='disabled' WHERE user_id=$1", f.UserID)
	if _, err := f.q.SeeyonLockReceiptAuthorization(ctx, db.SeeyonLockReceiptAuthorizationParams{WorkspaceID: task.WorkspaceID, TaskID: task.ID, AuthorizationEpoch: f.epoch}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("revoked binding accepted: %v", err)
	}
}

func TestRenewedDirectoryWaitLeaseExpiresButUnobservedWaitDoesNot(t *testing.T) {
	f := setupLease(t)
	ctx := context.Background()
	renewed := f.task(t, "waiting_local_directory")
	candidate := f.overdue(t, renewed)
	unobserved := f.task(t, "waiting_local_directory")
	f.InsertNoID(t, "seeyon_execution_lease", testutil.Cols{
		"workspace_id": unobserved.WorkspaceID, "task_id": unobserved.ID, "runtime_id": unobserved.RuntimeID,
		"dispatched_at": unobserved.DispatchedAt, "expires_at": testutil.Raw("now()-interval '5 minutes'"),
		"first_expired_at": testutil.Raw("now()-interval '4 minutes'"),
	}, "task_id=$1", unobserved.ID)
	rows, err := (Store{Q: f.q}).ObserveExpired(ctx, LeaseBatchSize)
	if err != nil || len(rows) != 1 || rows[0].Task.ID != renewed.ID {
		t.Fatalf("directory-wait expiry=%v err=%v", rows, err)
	}
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := LockExpired(ctx, db.New(tx), candidate); err != nil {
		t.Fatalf("renewed waiting phase not lockable: %v", err)
	}
	if _, err := LockExpired(ctx, db.New(tx), Candidate{Task: unobserved}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unknown waiting phase expired: %v", err)
	}
}

func TestRuntimeLifecycleAndClaimBarriersSurviveDetachedTaskRuntime(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "ldap")
	f := setupLease(t)
	ctx := context.Background()
	task := f.task(t, "running")
	issue := f.Issue(t, "Stop proof issue")
	f.Exec(t, "UPDATE agent_task_queue SET issue_id=$2 WHERE id=$1", task.ID, issue)
	task.IssueID = util.MustParseUUID(issue)
	runtime, err := f.q.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	if err := GuardRuntimeStop(ctx, f.q, runtime); err != nil {
		t.Fatalf("healthy runtime blocked: %v", err)
	}
	candidate := f.overdue(t, task)
	if err := MarkStopPending(ctx, f.q, candidate); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='cancelled',failure_reason='ldap_execution_lease_lapsed',completed_at=now() WHERE id=$1", task.ID)
	for _, detach := range []bool{false, true} {
		if detach {
			f.Exec(t, "UPDATE agent_task_queue SET runtime_id=NULL WHERE id=$1", task.ID)
		}
		if err := GuardRuntimeStop(ctx, f.q, runtime); !errors.Is(err, ErrStopPending) {
			t.Fatalf("runtime pending stop barrier missing detach=%t err=%v", detach, err)
		}
		busy, err := f.q.SeeyonHasExecutionLeaseConflict(ctx, db.SeeyonHasExecutionLeaseConflictParams{WorkspaceID: task.WorkspaceID, TaskID: util.MustParseUUID("0dac7220-6d16-4299-b29a-3e189c3325ed"), AgentID: task.AgentID, IssueID: task.IssueID})
		if err != nil || !busy {
			t.Fatalf("claim stop barrier missing detach=%t busy=%t err=%v", detach, busy, err)
		}
	}
}
