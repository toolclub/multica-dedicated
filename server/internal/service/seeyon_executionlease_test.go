package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/ldapauth"
	"github.com/multica-ai/multica/server/internal/seeyon/executionlease"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type leaseServiceFixture struct {
	f     *testutil.Fixture
	s     *TaskService
	task  db.AgentTaskQueue
	epoch pgtype.UUID
}

func TestLDAPLeaseExpiredStopReconstitutesOriginatorCredentials(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprint("missing=", missing), func(t *testing.T) {
			f := leaseServiceTest(t)
			resolver := &retryOverlayResolver{refs: []string{"TOKEN"}, overlay: &variables.Overlay{Credentials: map[string]string{"TOKEN": "fixture-value"}}}
			if missing {
				resolver.err = &variables.MissingVariableError{Missing: []string{"TOKEN"}}
			}
			f.s.VariableResolver = resolver
			f.f.Exec(t, `UPDATE agent_task_queue SET runtime_credential_overlay='{"credentials":{"old":"sealed"}}'::jsonb WHERE id=$1`, f.task.ID)
			f.expire(t)
			if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND runtime_credential_overlay IS NULL", f.task.ID); n != 1 {
				t.Fatal("terminal trigger did not clear the original credentials")
			}
			if _, err := f.s.SettleLDAPLeaseStop(f.receipt(), f.task.ID, "", "", "", ""); err != nil {
				t.Fatal(err)
			}
			want := 1
			if missing {
				want = 0
			}
			if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != want {
				t.Fatalf("retry count=%d want=%d", n, want)
			}
			if !missing && f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1 AND originator_user_id=$2 AND runtime_credential_overlay IS NOT NULL", f.task.ID, f.task.OriginatorUserID) != 1 {
				t.Fatal("retry lost the originator or sealed credentials")
			}
		})
	}
}

func leaseServiceTest(t *testing.T) leaseServiceFixture {
	t.Helper()
	t.Setenv("AUTH_PROVIDER", "ldap")
	pool := sharedTestPool(t)
	f := testutil.New(pool, "", "")
	f.UserID = f.Insert(t, "user", testutil.Cols{"name": "Lease regression", "email": uuid.NewString() + "@example.test"})
	f.WorkspaceID = f.Insert(t, "workspace", testutil.Cols{"name": "Lease regression", "slug": uuid.NewString(), "issue_prefix": "LRS"})
	f.Insert(t, "member", testutil.Cols{"workspace_id": f.WorkspaceID, "user_id": f.UserID, "role": "owner"})
	runtime := f.Runtime(t, "Fake lease runtime")
	agent := f.Agent(t, "Fake lease agent", runtime)
	issue := f.Issue(t, "Lease regression", testutil.Cols{"assignee_type": "agent", "assignee_id": agent, "status": "in_progress"})
	taskID := f.Task(t, agent, testutil.Cols{"workspace_id": f.WorkspaceID, "runtime_id": runtime, "issue_id": issue,
		"originator_user_id": f.UserID, "initiator_user_id": f.UserID, "accountable_user_id": f.UserID, "status": "running", "dispatched_at": testutil.Raw("now() - interval '10 minutes'"),
		"started_at": testutil.Raw("now() - interval '10 minutes'"), "max_attempts": 2})
	q := db.New(pool)
	task, err := q.GetAgentTask(context.Background(), util.MustParseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	epoch := util.MustParseUUID(uuid.NewString())
	f.InsertNoID(t, "ldap_user_binding", testutil.Cols{"directory_id": uuid.NewString(), "subject_id": uuid.NewString(), "user_id": f.UserID, "login_name": "lease-regression", "epoch": epoch}, "user_id=$1", f.UserID)
	if err := executionlease.Renew(context.Background(), q, task, epoch); err != nil {
		t.Fatal(err)
	}
	f.Cleanup(t, "DELETE FROM seeyon_execution_lease WHERE workspace_id=$1", f.WorkspaceID)
	f.Cleanup(t, "DELETE FROM agent_task_queue WHERE workspace_id=$1", f.WorkspaceID)
	s := NewTaskService(q, pool, nil, events.New())
	return leaseServiceFixture{f: f, s: s, task: task, epoch: epoch}
}

func (f leaseServiceFixture) expire(t *testing.T) {
	t.Helper()
	f.f.Exec(t, "UPDATE seeyon_execution_lease SET expires_at=now()-interval '5 minutes',first_expired_at=now()-interval '4 minutes' WHERE task_id=$1", f.task.ID)
	if err := f.s.ExpireLDAPExecutionLease(context.Background(), executionlease.Candidate{Task: f.task, Epoch: f.epoch}); err != nil {
		t.Fatal(err)
	}
}

func (f leaseServiceFixture) receipt() context.Context {
	return executionlease.WithReceipt(context.Background(), executionlease.Receipt{RuntimeID: f.task.RuntimeID, DispatchedAt: f.task.DispatchedAt.Time, Epoch: f.epoch})
}

func TestLDAPLeaseExpiryStopsDisplayButBlocksReplacement(t *testing.T) {
	f := leaseServiceTest(t)
	f.expire(t)
	got, err := f.s.Queries.GetAgentTask(context.Background(), f.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "cancelled" || got.LdapStopAckAt.Valid || got.FailureReason.String != executionlease.FailureLeaseLapsed {
		t.Fatalf("expiry = %+v", got)
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 0 {
		t.Fatalf("unproven stop spawned %d retries", n)
	}
	candidate := got
	candidate.ID = util.MustParseUUID(uuid.NewString())
	if err := f.s.guardLDAPExecutionRecovery(context.Background(), f.s.Queries, candidate); !errors.Is(err, ErrLDAPExecutionStopPending) {
		t.Fatalf("replacement guard=%v", err)
	}
}

func TestLDAPLeaseLateCompletionRestoresAndSettlesAtomically(t *testing.T) {
	f := leaseServiceTest(t)
	f.expire(t)
	ctx := f.receipt()
	got, changed, err := f.s.CompleteTaskWithTransition(ctx, f.task.ID, []byte(`{"output":"original completed result"}`), "session-kept", "/tmp/fake-work", "branch-kept", false, "", "")
	if err != nil || !changed || got.Status != "completed" {
		t.Fatalf("late result status=%v changed=%v err=%v", got, changed, err)
	}
	lease, err := f.s.Queries.SeeyonGetExecutionLease(ctx, db.SeeyonGetExecutionLeaseParams{WorkspaceID: f.task.WorkspaceID, TaskID: f.task.ID})
	if err != nil || lease.State != "stopped" {
		t.Fatalf("lease=%+v err=%v", lease, err)
	}
	if _, changed, err := f.s.CompleteTaskWithTransition(ctx, f.task.ID, []byte(`{"output":"duplicate"}`), "", "", "", false, "", ""); err != nil || changed {
		t.Fatalf("replay changed=%v err=%v", changed, err)
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 0 {
		t.Fatalf("completion created retry=%d", n)
	}
}

func TestLDAPLeaseStopReceiptRetriesOnceAndAcknowledges(t *testing.T) {
	f := leaseServiceTest(t)
	f.expire(t)
	for i := 0; i < 2; i++ {
		got, err := f.s.SettleLDAPLeaseStop(f.receipt(), f.task.ID, "branch-kept", "/tmp/fake-project", "", "")
		if err != nil || got.Status != "failed" {
			t.Fatalf("stop status=%v err=%v", got, err)
		}
	}
	got, err := f.s.Queries.GetAgentTask(context.Background(), f.task.ID)
	if err != nil || !got.LdapStopAckAt.Valid {
		t.Fatalf("stop receipt missing %+v err=%v", got, err)
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 1 {
		t.Fatalf("expected one native retry, got %d", n)
	}
}

func TestLDAPLeaseStopDoesNotRetryRevokedOrPreservedWork(t *testing.T) {
	for _, scenario := range []string{"revoked", "preserved-work", "budget"} {
		t.Run(scenario, func(t *testing.T) {
			f := leaseServiceTest(t)
			f.expire(t)
			var deliveryError string
			if scenario == "revoked" {
				f.s.AuthorizeExecution = func(context.Context, db.AgentTaskQueue) error { return errors.New("revoked") }
			}
			if scenario == "preserved-work" {
				deliveryError = "worktree was preserved; inspect it before retry"
			}
			if scenario == "budget" {
				f.f.Exec(t, "UPDATE agent_task_queue SET max_attempts=1 WHERE id=$1", f.task.ID)
			}
			if _, err := f.s.SettleLDAPLeaseStop(f.receipt(), f.task.ID, "", "", "", deliveryError); err != nil {
				t.Fatal(err)
			}
			if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 0 {
				t.Fatalf("unsafe retry count %d", n)
			}
		})
	}
}

func TestLDAPLeaseStaleReceiptCannotRestoreOtherDispatch(t *testing.T) {
	f := leaseServiceTest(t)
	f.expire(t)
	ctx := executionlease.WithReceipt(context.Background(), executionlease.Receipt{RuntimeID: f.task.RuntimeID, Epoch: f.epoch, DispatchedAt: f.task.DispatchedAt.Time.Add(time.Second)})
	if _, _, err := f.s.CompleteTaskWithTransition(ctx, f.task.ID, []byte(`{}`), "", "", "", false, "", ""); err == nil {
		t.Fatal("stale receipt accepted")
	}
	if got := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='cancelled' AND ldap_stop_ack_at IS NULL", f.task.ID); got != 1 {
		t.Fatal("stale receipt changed current run")
	}
}

func TestLDAPLeaseExplicitCancelAfterExpirySuppressesRecovery(t *testing.T) {
	f := leaseServiceTest(t)
	f.expire(t)
	if _, err := f.s.CancelTaskByUser(context.Background(), f.task.ID, TaskCancellationActor{Type: "member", ID: util.MustParseUUID(f.f.UserID), Name: "User"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SettleLDAPLeaseStop(f.receipt(), f.task.ID, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.Queries.GetAgentTask(context.Background(), f.task.ID)
	if err != nil || got.Status != "cancelled" || got.CancelledByName.String != "User" || !got.LdapStopAckAt.Valid {
		t.Fatalf("explicitcancel=%+v err=%v", got, err)
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 0 {
		t.Fatal("explicit cancellation resumed")
	}
}

func TestLDAPLeaseResultRechecksCurrentEpochInsideTransaction(t *testing.T) {
	f := leaseServiceTest(t)
	f.f.Exec(t, "UPDATE ldap_user_binding SET epoch=gen_random_uuid(),state='disabled' WHERE user_id=$1", f.f.UserID)
	_, changed, err := f.s.CompleteTaskWithTransition(f.receipt(), f.task.ID, []byte(`{"output":"must not commit"}`), "", "", "", false, "", "")
	if !errors.Is(err, ldapauth.ErrRevoked) {
		t.Fatalf("revoked receipt must return rejection, got %v", err)
	}
	if changed {
		t.Fatal("revoked epoch completed task")
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='running' AND result IS NULL", f.task.ID); n != 1 {
		t.Fatal("revoked receipt changed original run")
	}
}

func TestLDAPLeasePendingStopPreventsRuntimeTeardown(t *testing.T) {
	f := leaseServiceTest(t)
	f.expire(t)
	for _, cancelActive := range []bool{false, true} {
		tx, err := f.f.Pool.Begin(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_, err = TeardownRuntime(context.Background(), f.s.Queries.WithTx(tx), f.task.RuntimeID, RuntimeTeardownOptions{CancelNonTerminalTasks: cancelActive})
		_ = tx.Rollback(context.Background())
		if !errors.Is(err, ErrRuntimeNotDrained) {
			t.Fatalf("pending stop teardown allowed cancelActive=%v err=%v", cancelActive, err)
		}
	}
}

func TestLDAPLeaseChatStopPreservesSessionAndSerialBarrier(t *testing.T) {
	f := leaseServiceTest(t)
	session := f.f.ChatSession(t, util.UUIDToString(f.task.AgentID))
	f.f.Exec(t, "UPDATE agent_task_queue SET issue_id=NULL,chat_session_id=$2,session_id='chat-session-kept' WHERE id=$1", f.task.ID, session)
	var err error
	f.task, err = f.s.Queries.GetAgentTask(context.Background(), f.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.expire(t)
	next := f.task
	next.ID = util.MustParseUUID(uuid.NewString())
	if err := f.s.guardLDAPExecutionRecovery(context.Background(), f.s.Queries, next); !errors.Is(err, ErrLDAPExecutionStopPending) {
		t.Fatalf("chat barrier=%v", err)
	}
	if _, err := f.s.SettleLDAPLeaseStop(f.receipt(), f.task.ID, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1 AND chat_session_id=$2", f.task.ID, session); n != 1 {
		t.Fatalf("chat retries=%d", n)
	}
	got, err := f.s.Queries.GetAgentTask(context.Background(), f.task.ID)
	if err != nil || got.SessionID.String != "chat-session-kept" || !got.LdapStopAckAt.Valid {
		t.Fatalf("chat continuity=%+v err=%v", got, err)
	}
}

func TestLDAPLeaseLateResultFailureRollsBackRestoration(t *testing.T) {
	f := leaseServiceTest(t)
	f.expire(t)
	if _, _, err := f.s.CompleteTaskWithTransition(f.receipt(), f.task.ID, []byte(`invalid-json`), "", "", "", false, "", ""); err == nil {
		t.Fatal("expected JSON failure")
	}
	got, err := f.s.Queries.GetAgentTask(context.Background(), f.task.ID)
	if err != nil || got.Status != "cancelled" || got.FailureReason.String != executionlease.FailureLeaseLapsed {
		t.Fatalf("transaction leaked intermediate state %+v err=%v", got, err)
	}
	lease, err := f.s.Queries.SeeyonGetExecutionLease(context.Background(), db.SeeyonGetExecutionLeaseParams{WorkspaceID: f.task.WorkspaceID, TaskID: f.task.ID})
	if err != nil || lease.State != "stop_pending" {
		t.Fatal("transaction removed stop barrier")
	}
}

func TestLDAPLeaseRestartAcknowledgesExpiredRunAndRetries(t *testing.T) {
	f := leaseServiceTest(t)
	f.expire(t)
	rows, err := f.s.RecoverOrphanedTasksForRuntime(context.Background(), f.task.RuntimeID)
	if err != nil || len(rows) != 1 || !rows[0].LdapStopAckAt.Valid {
		t.Fatalf("recovered=%+v err=%v", rows, err)
	}
	if got := f.s.HandleFailedTasks(context.Background(), rows); got != 1 {
		t.Fatalf("expected one retry, got %d", got)
	}
	if n := f.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE retry_of_task_id=$1", f.task.ID); n != 1 {
		t.Fatal("restart did not create recovery")
	}
}
