-- Flow ("需求流速") rollups for the workspace dashboard.
--
-- Where the run-time rollups collapse a task to a single duration
-- (completed_at - started_at), the flow rollups split each terminal task
-- into the three wait/execute stages of its lifecycle, so the dashboard can
-- show how long work sat around versus how long it actually ran:
--
--   queue:  created_at    -> dispatched_at   (waiting to be picked up)
--   wait:   dispatched_at -> started_at      (picked up, not yet running;
--                                             includes waiting_local_directory)
--   run:    started_at    -> completed_at    (actually executing)
--
-- The viewer's tz slices the calendar day, exactly like ListDashboardRunTimeDaily,
-- so the Flow tab's day boundaries line up with Cost / Tokens / Time / Tasks.
-- Only terminal tasks (completed, failed, cancelled) with all three timestamps
-- populated contribute; a task cancelled before it ever dispatched has no
-- finite queue/wait to attribute. GREATEST(...,0) guards a reclaimed task whose
-- dispatched_at was overwritten forward past an earlier timestamp.

-- name: ListDashboardFlowDaily :many
-- Daily per-date stage durations + terminal-task counts for the workspace,
-- optionally scoped to a single project. `completed_count` is the throughput
-- numerator; `task_count` is the denominator for the per-task averages.
--
-- @since is the viewer's local start-of-day-(N) (parseSinceParamInTZ) — passed
-- straight through, NOT re-truncated; see ListDashboardUsageDaily.
SELECT
    DATE(atq.completed_at AT TIME ZONE sqlc.arg('tz')::text) AS date,
    COUNT(*) FILTER (WHERE atq.status = 'completed')::int AS completed_count,
    COUNT(*) FILTER (WHERE atq.status = 'failed')::int AS failed_count,
    COUNT(*) FILTER (WHERE atq.status = 'cancelled')::int AS cancelled_count,
    COUNT(*)::int AS task_count,
    COALESCE(SUM(GREATEST(EXTRACT(EPOCH FROM (atq.dispatched_at - atq.created_at)), 0))::bigint, 0)::bigint AS queue_seconds,
    COALESCE(SUM(GREATEST(EXTRACT(EPOCH FROM (atq.started_at - atq.dispatched_at)), 0))::bigint, 0)::bigint AS wait_seconds,
    COALESCE(SUM(GREATEST(EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at)), 0))::bigint, 0)::bigint AS run_seconds
FROM agent_task_queue atq
LEFT JOIN issue i ON i.id = atq.issue_id
WHERE atq.workspace_id = $1
  AND atq.status IN ('completed', 'failed', 'cancelled')
  AND atq.dispatched_at IS NOT NULL
  AND atq.started_at IS NOT NULL
  AND atq.completed_at IS NOT NULL
  AND atq.completed_at >= sqlc.arg('since')::timestamptz
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
GROUP BY DATE(atq.completed_at AT TIME ZONE sqlc.arg('tz')::text)
ORDER BY DATE(atq.completed_at AT TIME ZONE sqlc.arg('tz')::text) DESC;

-- name: GetDashboardHumanWait :one
-- Window-level human wait ("等用户实际确认"): how long issues that LEFT a
-- tracked status inside the window had accumulated in it. Sourced from the
-- zero-growth accumulator columns on `issue` (migration 564), maintained by
-- `trg_issue_wait_accumulators`.
--
-- The window closes on `<status>_ended_at` (when the issue left the status)
-- and an issue only counts if it left in the window; `review_issue_count` /
-- `blocked_issue_count` are the average denominators. `@since` is the viewer's
-- exact N-day cutoff (parseExactSinceParamInTZ) — there is no date bucket here,
-- so nothing is trimmed client-side.
--
-- project_id scopes to `issue.project_id`; the caller passes NULL for "all".
SELECT
    COALESCE(SUM(in_review_seconds) FILTER (WHERE in_review_ended_at >= sqlc.arg('since')::timestamptz), 0)::bigint AS review_seconds,
    COUNT(*) FILTER (WHERE in_review_ended_at >= sqlc.arg('since')::timestamptz)::int AS review_issue_count,
    COALESCE(SUM(blocked_seconds) FILTER (WHERE blocked_ended_at >= sqlc.arg('since')::timestamptz), 0)::bigint AS blocked_seconds,
    COUNT(*) FILTER (WHERE blocked_ended_at >= sqlc.arg('since')::timestamptz)::int AS blocked_issue_count
FROM issue
WHERE workspace_id = $1
  AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id'))
  AND (
    in_review_ended_at >= sqlc.arg('since')::timestamptz
    OR blocked_ended_at >= sqlc.arg('since')::timestamptz
  );

