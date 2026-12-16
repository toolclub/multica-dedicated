-- name: SeeyonRenewExecutionLease :one
-- The task lock orders renewal against native terminal transitions. A stopped
-- dispatch cannot be resurrected by a renewal read before cancellation.
WITH live AS (
    SELECT t.id, t.workspace_id, t.runtime_id, t.dispatched_at
    FROM agent_task_queue t
    WHERE t.workspace_id = sqlc.arg(workspace_id)
      AND t.id = sqlc.arg(task_id)
      AND t.runtime_id = sqlc.arg(runtime_id)
      AND t.dispatched_at = sqlc.arg(dispatched_at)
      AND t.status IN ('dispatched', 'running', 'waiting_local_directory')
    FOR UPDATE
)
INSERT INTO seeyon_execution_lease (task_id, workspace_id, runtime_id, dispatched_at, authorization_epoch, renewed_at, expires_at)
SELECT id, workspace_id, runtime_id, dispatched_at, sqlc.arg(authorization_epoch), clock_timestamp(), clock_timestamp() + interval '15 seconds'
FROM live
ON CONFLICT (task_id) DO UPDATE
SET workspace_id = EXCLUDED.workspace_id,
    runtime_id = EXCLUDED.runtime_id,
    dispatched_at = EXCLUDED.dispatched_at,
    authorization_epoch = EXCLUDED.authorization_epoch,
    renewed_at = EXCLUDED.renewed_at,
    expires_at = EXCLUDED.expires_at,
    first_expired_at = NULL,
    state = 'active',
    updated_at = clock_timestamp()
WHERE seeyon_execution_lease.state = 'active'
RETURNING *;

-- name: SeeyonBootstrapExecutionLeases :execrows
-- Existing daemons can populate a real renewal during the shared observation
-- window. A NULL renewed_at never serves as evidence that a process stopped.
WITH missing AS (
    SELECT t.id, t.workspace_id, t.runtime_id, t.dispatched_at
    FROM agent_task_queue t
    WHERE t.status = 'running' AND t.runtime_id IS NOT NULL AND t.dispatched_at IS NOT NULL
      AND NOT EXISTS (SELECT 1 FROM seeyon_execution_lease l WHERE l.task_id = t.id AND l.workspace_id = t.workspace_id)
    ORDER BY t.started_at, t.id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF t SKIP LOCKED
)
INSERT INTO seeyon_execution_lease (task_id, workspace_id, runtime_id, dispatched_at, expires_at, first_expired_at)
SELECT id, workspace_id, runtime_id, dispatched_at, clock_timestamp(), clock_timestamp()
FROM missing
ON CONFLICT (task_id) DO NOTHING;

-- name: SeeyonObserveExpiredExecutionLeases :execrows
-- first_expired_at is durable and shared by all replicas; a process restart or
-- a rolling deployment cannot extend the window on each scan.
WITH due AS (
    SELECT l.task_id, l.workspace_id
    FROM seeyon_execution_lease l
    JOIN agent_task_queue t ON t.id = l.task_id AND t.workspace_id = l.workspace_id
    WHERE l.state = 'active' AND l.expires_at <= clock_timestamp()
      AND l.first_expired_at IS NULL
      AND (t.status = 'running' OR (t.status = 'waiting_local_directory' AND l.renewed_at IS NOT NULL))
      AND t.runtime_id = l.runtime_id AND t.dispatched_at = l.dispatched_at
    ORDER BY l.expires_at, l.task_id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF l SKIP LOCKED
)
UPDATE seeyon_execution_lease l
SET first_expired_at = clock_timestamp(), updated_at = clock_timestamp()
FROM due
WHERE l.workspace_id = due.workspace_id AND l.task_id = due.task_id;

-- name: SeeyonListExpiredExecutionLeases :many
SELECT sqlc.embed(t), l.authorization_epoch FROM seeyon_execution_lease l
JOIN agent_task_queue t ON t.id = l.task_id AND t.workspace_id = l.workspace_id
WHERE l.state = 'active' AND l.expires_at <= clock_timestamp()
  AND l.first_expired_at <= clock_timestamp() - sqlc.arg(recovery_grace_seconds)::double precision * interval '1 second'
  AND (t.status = 'running' OR (t.status = 'waiting_local_directory' AND l.renewed_at IS NOT NULL))
  AND t.runtime_id = l.runtime_id AND t.dispatched_at = l.dispatched_at
ORDER BY l.expires_at, l.task_id
LIMIT sqlc.arg(batch_size);

-- name: SeeyonGetExecutionLease :one
SELECT * FROM seeyon_execution_lease
WHERE workspace_id = sqlc.arg(workspace_id) AND task_id = sqlc.arg(task_id);

-- name: SeeyonLockExecutionLease :one
SELECT * FROM seeyon_execution_lease
WHERE workspace_id = sqlc.arg(workspace_id) AND task_id = sqlc.arg(task_id)
FOR UPDATE;

-- name: SeeyonLockExecutionLeaseTask :one
SELECT * FROM agent_task_queue
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(task_id)
FOR UPDATE;

-- name: SeeyonMarkExecutionLeaseStopPending :execrows
UPDATE seeyon_execution_lease
SET state = 'stop_pending', updated_at = clock_timestamp()
WHERE workspace_id = sqlc.arg(workspace_id) AND task_id = sqlc.arg(task_id)
  AND runtime_id = sqlc.arg(runtime_id) AND dispatched_at = sqlc.arg(dispatched_at)
  AND state = 'active';

-- name: SeeyonRestoreLeaseStoppedRun :one
-- Only the exact quarantined dispatch can submit a late terminal result.
-- The caller validates the receipt identity and holds the native task lock.
WITH authorized AS (
    SELECT b.user_id FROM ldap_user_binding b
    JOIN agent_task_queue source ON b.user_id = COALESCE(source.originator_user_id, source.initiator_user_id)
    WHERE source.workspace_id = sqlc.arg(workspace_id) AND source.id = sqlc.arg(task_id)
      AND b.state = 'active' AND b.epoch = sqlc.arg(authorization_epoch)
    FOR SHARE OF b
)
UPDATE agent_task_queue t
SET status = 'running', completed_at = NULL, error = NULL, failure_reason = NULL
WHERE t.workspace_id = sqlc.arg(workspace_id) AND t.id = sqlc.arg(task_id)
  AND t.runtime_id = sqlc.arg(runtime_id) AND t.dispatched_at = sqlc.arg(dispatched_at)
  AND t.status = 'cancelled' AND t.failure_reason = 'ldap_execution_lease_lapsed'
  AND t.ldap_stop_ack_at IS NULL
  AND (sqlc.arg(allow_revoked)::boolean OR EXISTS (SELECT 1 FROM authorized))
  AND EXISTS (SELECT 1 FROM seeyon_execution_lease l
              WHERE l.workspace_id = t.workspace_id AND l.task_id = t.id
                AND l.runtime_id = t.runtime_id AND l.dispatched_at = t.dispatched_at
                AND l.state = 'stop_pending'
                AND (l.authorization_epoch IS NULL OR l.authorization_epoch = sqlc.arg(authorization_epoch)))
RETURNING t.*;

-- name: SeeyonAcknowledgeExecutionStop :exec
WITH candidate AS (
    SELECT t.id, t.workspace_id, t.runtime_id, t.dispatched_at
    FROM agent_task_queue t
    WHERE t.workspace_id = sqlc.arg(workspace_id) AND t.id = sqlc.arg(task_id)
      AND t.runtime_id = sqlc.arg(runtime_id) AND t.dispatched_at = sqlc.arg(dispatched_at)
    FOR UPDATE
), stopped AS (
    UPDATE seeyon_execution_lease AS lease
    SET state = 'stopped', updated_at = clock_timestamp()
    FROM candidate c
    WHERE lease.workspace_id = c.workspace_id AND lease.task_id = c.id
      AND lease.runtime_id = c.runtime_id AND lease.dispatched_at = c.dispatched_at
    RETURNING lease.task_id, lease.workspace_id, lease.runtime_id, lease.dispatched_at
)
UPDATE agent_task_queue t
SET ldap_stop_ack_at = COALESCE(t.ldap_stop_ack_at, clock_timestamp())
FROM candidate c
WHERE t.workspace_id = c.workspace_id AND t.id = c.id
  AND t.runtime_id = c.runtime_id AND t.dispatched_at = c.dispatched_at
  AND t.status IN ('cancelled', 'failed');

-- name: SeeyonHasExecutionLeaseConflict :one
SELECT EXISTS (
    SELECT 1 FROM seeyon_execution_lease l
    JOIN agent_task_queue t ON t.workspace_id = l.workspace_id AND t.id = l.task_id
    WHERE l.workspace_id = sqlc.arg(workspace_id) AND l.state = 'stop_pending'
      AND t.id <> sqlc.arg(task_id)
      AND t.dispatched_at = l.dispatched_at AND t.ldap_stop_ack_at IS NULL
      AND ((sqlc.narg(issue_id)::uuid IS NOT NULL AND t.issue_id = sqlc.narg(issue_id) AND t.agent_id = sqlc.arg(agent_id))
        OR (sqlc.narg(chat_session_id)::uuid IS NOT NULL AND t.chat_session_id = sqlc.narg(chat_session_id)))
)::boolean;

-- name: SeeyonLockExpiredExecutionLeaseTask :one
SELECT t.* FROM agent_task_queue t
WHERE t.workspace_id = sqlc.arg(workspace_id) AND t.id = sqlc.arg(task_id)
  AND t.runtime_id = sqlc.arg(runtime_id) AND t.dispatched_at = sqlc.arg(dispatched_at)
  AND t.status IN ('running', 'waiting_local_directory')
  AND EXISTS (
    SELECT 1 FROM seeyon_execution_lease l
    WHERE l.workspace_id = t.workspace_id AND l.task_id = t.id
      AND l.runtime_id = t.runtime_id AND l.dispatched_at = t.dispatched_at
      AND l.authorization_epoch IS NOT DISTINCT FROM sqlc.narg(authorization_epoch)::uuid
      AND (t.status = 'running' OR l.renewed_at IS NOT NULL)
      AND l.state = 'active' AND l.expires_at <= clock_timestamp()
      AND l.first_expired_at <= clock_timestamp() - sqlc.arg(recovery_grace_seconds)::double precision * interval '1 second'
  )
FOR UPDATE OF t SKIP LOCKED;


-- name: SeeyonRetireTerminalExecutionLeases :execrows
-- Ordinary old-client completions do not know about this table. Retire their
-- observations in bounded batches, but never erase a pending-stop barrier.
WITH terminal AS (
    SELECT l.task_id, l.workspace_id
    FROM seeyon_execution_lease l
    LEFT JOIN agent_task_queue t ON t.id = l.task_id AND t.workspace_id = l.workspace_id
    WHERE l.state = 'active'
      AND (t.id IS NULL OR t.status IN ('completed', 'failed') OR (t.status = 'cancelled' AND t.ldap_stop_ack_at IS NOT NULL))
    ORDER BY l.expires_at, l.task_id
    LIMIT sqlc.arg(batch_size)
    FOR UPDATE OF l SKIP LOCKED
)
UPDATE seeyon_execution_lease l
SET state = 'stopped', updated_at = clock_timestamp()
FROM terminal t
WHERE l.workspace_id = t.workspace_id AND l.task_id = t.task_id;

-- name: SeeyonCancelLeaseRecoveryByUser :one
-- A user can suppress recovery after expiry while retaining the stop barrier.
UPDATE agent_task_queue t
SET failure_reason = 'ldap_execution_stopped',
    error = 'Recovery cancelled by user',
    cancelled_by_type = sqlc.arg(cancelled_by_type),
    cancelled_by_id = sqlc.narg(cancelled_by_id),
    cancelled_by_name = sqlc.narg(cancelled_by_name)
WHERE t.workspace_id = sqlc.arg(workspace_id) AND t.id = sqlc.arg(task_id)
  AND t.status = 'cancelled' AND t.failure_reason = 'ldap_execution_lease_lapsed'
  AND t.ldap_stop_ack_at IS NULL
  AND EXISTS (SELECT 1 FROM seeyon_execution_lease l
              WHERE l.workspace_id = t.workspace_id AND l.task_id = t.id
                AND l.runtime_id = t.runtime_id AND l.dispatched_at = t.dispatched_at
                AND l.state = 'stop_pending')
RETURNING t.*;

-- name: SeeyonRecoverLeaseStoppedTasks :many
-- Runtime recovery is the authenticated daemon's proof that its previous
-- process no longer owns these cancelled dispatches. Keep user/security
-- cancellations terminal; only infrastructure loss may enter native retry.
-- workspace_id is the runtime's owning workspace, not the receiving workspace
-- of a shared-agent run. Each lease still joins its task's exact workspace.
WITH candidates AS MATERIALIZED (
    SELECT t.id, t.workspace_id, t.runtime_id, t.dispatched_at
    FROM agent_task_queue t
    WHERE t.runtime_id = sqlc.arg(runtime_id)
      AND EXISTS (SELECT 1 FROM agent_runtime r WHERE r.id = t.runtime_id AND r.workspace_id = sqlc.arg(workspace_id))
      AND t.status = 'cancelled' AND t.ldap_stop_ack_at IS NULL
      AND EXISTS (
        SELECT 1 FROM seeyon_execution_lease l
        WHERE l.workspace_id = t.workspace_id AND l.task_id = t.id
          AND l.runtime_id = t.runtime_id AND l.dispatched_at = t.dispatched_at
          AND l.state = 'stop_pending'
      )
    ORDER BY t.id
    FOR UPDATE OF t
), stopped AS (
    UPDATE seeyon_execution_lease l
    SET state = 'stopped', updated_at = clock_timestamp()
    FROM candidates c
    WHERE l.workspace_id = c.workspace_id AND l.task_id = c.id
      AND l.runtime_id = c.runtime_id AND l.dispatched_at = c.dispatched_at
      AND l.state = 'stop_pending'
    RETURNING l.task_id, l.workspace_id, l.runtime_id, l.dispatched_at
), acknowledged AS (
    UPDATE agent_task_queue t
    SET ldap_stop_ack_at = clock_timestamp(),
        status = CASE WHEN t.failure_reason = 'ldap_execution_lease_lapsed' THEN 'failed' ELSE t.status END,
        error = CASE WHEN t.failure_reason = 'ldap_execution_lease_lapsed' THEN 'Execution lost its lease before its daemon restarted' ELSE t.error END
    FROM stopped l
    WHERE t.workspace_id = l.workspace_id AND t.id = l.task_id
      AND t.runtime_id = l.runtime_id AND t.dispatched_at = l.dispatched_at
      AND t.status = 'cancelled' AND t.ldap_stop_ack_at IS NULL
    RETURNING t.*
)
SELECT * FROM acknowledged WHERE status = 'failed' AND failure_reason = 'ldap_execution_lease_lapsed';

-- name: SeeyonLockReceiptAuthorization :one
-- Lock the current originator identity through the terminal transaction, not
-- just while decoding HTTP headers. Revocation then linearizes before or after
-- a receipt rather than being lost while the task writer waits on its lock.
SELECT b.user_id FROM ldap_user_binding b
JOIN agent_task_queue t ON b.user_id = COALESCE(t.originator_user_id, t.initiator_user_id)
WHERE t.workspace_id = sqlc.arg(workspace_id) AND t.id = sqlc.arg(task_id)
  AND b.state = 'active' AND b.epoch = sqlc.arg(authorization_epoch)
FOR SHARE OF b;

-- name: SeeyonDeleteExecutionLeasesForWorkspace :exec
DELETE FROM seeyon_execution_lease WHERE workspace_id = sqlc.arg(workspace_id);

-- name: SeeyonRuntimeHasPendingExecutionStop :one
SELECT EXISTS (
    SELECT 1 FROM seeyon_execution_lease l
    JOIN agent_task_queue t ON t.workspace_id = l.workspace_id AND t.id = l.task_id
    JOIN agent_runtime r ON r.id = l.runtime_id
    WHERE r.workspace_id = sqlc.arg(workspace_id) AND r.id = sqlc.arg(runtime_id)
      AND l.state = 'stop_pending' AND t.ldap_stop_ack_at IS NULL
      AND t.dispatched_at = l.dispatched_at
)::boolean;
