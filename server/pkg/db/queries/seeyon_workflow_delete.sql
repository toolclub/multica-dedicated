-- name: SeeyonLockIssueDeletionActiveTasks :many
SELECT t.id FROM agent_task_queue t
JOIN issue i ON i.id=t.issue_id AND i.workspace_id=sqlc.arg(workspace_id)
WHERE i.id=ANY(sqlc.arg(issue_ids)::uuid[]) AND t.status IN ('queued','dispatched','running','waiting_local_directory','deferred')
ORDER BY t.id FOR UPDATE OF t NOWAIT;

-- name: SeeyonLockIssueDeletionAutopilotState :one
WITH locked_runs AS MATERIALIZED (
 SELECT r.id,r.quota_reservation_id FROM autopilot_run r
 JOIN autopilot a ON a.id=r.autopilot_id AND a.workspace_id=sqlc.arg(workspace_id)
 WHERE r.issue_id=ANY(sqlc.arg(issue_ids)::uuid[]) AND r.status IN ('issue_created','running')
 ORDER BY r.id FOR UPDATE OF r NOWAIT
), locked_reservations AS MATERIALIZED (
 SELECT q.id,q.workspace_id,q.period_start,q.period_end FROM autopilot_quota_reservation q
 WHERE q.workspace_id=sqlc.arg(workspace_id) AND q.state='reserved' AND q.id IN (SELECT quota_reservation_id FROM locked_runs)
 ORDER BY q.id FOR UPDATE OF q NOWAIT
), locked_periods AS MATERIALIZED (
 SELECT p.workspace_id,p.period_start,p.period_end FROM autopilot_quota_period p
 WHERE p.workspace_id=sqlc.arg(workspace_id) AND EXISTS(SELECT 1 FROM locked_reservations q WHERE q.workspace_id=p.workspace_id AND q.period_start=p.period_start AND q.period_end=p.period_end)
 ORDER BY p.workspace_id,p.period_start,p.period_end FOR UPDATE OF p NOWAIT
)
SELECT ((SELECT count(*) FROM locked_runs)+(SELECT count(*) FROM locked_reservations)+(SELECT count(*) FROM locked_periods))::bigint;
