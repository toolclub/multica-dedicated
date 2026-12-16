-- Cross-workspace agent sharing: workspace dashboard shared-usage segment and
-- unknown-cost-attribution reporting (sub-requirement ③, seeyon fork).
-- by AI.Coding
--
-- These queries are fork-only on purpose: the community dashboard queries
-- (`task_usage.sql`) keep only the cost narrowing that the attribution rule
-- needs; the shared segment and the unknown-attribution endpoint live here so
-- upstream syncs never have to merge this logic into a community file.
--
-- Both sides describe the same runs from opposite angles:
--   * shared_*: this workspace's agents invoked from ANOTHER workspace's
--     context. Usage only — no amount, because those runs' money is already in
--     the publisher's cost total (it owns the runtime).
--   * unattributed: runs whose runtime row is gone, so no one can carry their
--     cost. Usage only as well.
--
-- The usage side is not stored in `task_usage_hourly` (it has no issue/chat/
-- autopilot id), so it is derived from `task_usage` + `agent_task_queue` plus
-- the run's context: COALESCE(issue.workspace_id, chat_session.workspace_id,
-- autopilot.workspace_id, doc task workspace). The third source is the run_only autopilot key
-- (spec AR-2): those tasks have issue_id = NULL, so without it the receiver's
-- autopilot use of a shared agent would be invisible to the publisher's
-- dashboard. That is the same derivation the publisher summary uses
-- (`ListAgentShareUsageCost`).

-- name: ListDashboardSharedUsageDaily :many
-- Shared usage per (date, provider, model): this workspace's agents run from
-- another workspace's context. Attached by the handler onto the community
-- daily rows with the same (date, provider, model) key.
--
-- Lag semantics (spec Delta): shared_* is a SUBSET annotation of the hourly
-- totals, not an independent series. The hourly half trails by the 5-minute
-- rollup tick while this query reads `task_usage` directly, so a run inside
-- the lag window is simply absent here too — the handler drops any shared row
-- whose (date, provider, model) group has no hourly row. Shared usage can
-- therefore never appear before the totals that contain it.
--
-- `shared_task_count` is a per-(date, provider, model) COUNT(DISTINCT task_id),
-- i.e. an approximation of the number of runs: one run that reported two
-- models lands in two groups, and the client sums the groups. The UI says
-- "about N runs" for exactly this reason.
--
-- The shared population mirrors the rollup's: `atq.runtime_id IS NOT NULL`.
-- Rows whose runtime was unbound (NULL) are "attribution unknown" and are
-- covered by the unattributed notice, not by this segment; counting them would
-- let shared_* exceed the hourly totals it annotates. A run with no issue, no
-- chat session, no doc and no autopilot context belongs to no workspace and is counted
-- nowhere (COST-8): it stays unattributable.
SELECT
    DATE(task_usage_hour_bucket(tu.created_at) AT TIME ZONE sqlc.arg('tz')::text) AS date,
    LOWER(tu.provider) AS provider,
    tu.model,
    COUNT(DISTINCT tu.task_id)::int AS shared_task_count,
    SUM(tu.input_tokens)::bigint    AS shared_input_tokens,
    SUM(tu.output_tokens)::bigint   AS shared_output_tokens,
    SUM(tu.cache_read_tokens)::bigint  AS shared_cache_read_tokens,
    SUM(tu.cache_write_tokens)::bigint AS shared_cache_write_tokens
FROM task_usage tu
JOIN agent_task_queue atq ON atq.id = tu.task_id
JOIN agent a ON a.id = atq.agent_id
LEFT JOIN issue i ON i.id = atq.issue_id
LEFT JOIN chat_session cs ON cs.id = atq.chat_session_id
-- Third attribution key (spec AR-2): a run_only autopilot run has no issue and
-- no chat session; the autopilot names the workspace whose context it ran in.
LEFT JOIN autopilot_run apr ON apr.id = atq.autopilot_run_id
LEFT JOIN autopilot ap ON ap.id = apr.autopilot_id
-- Doc discussions pin the receiver on the task, including after doc deletion.
WHERE a.workspace_id = sqlc.arg('workspace_id')
  AND atq.runtime_id IS NOT NULL
  -- Same bucketed cutoff as the hourly half: `since` need not be
  -- hour-aligned (it is local start-of-day), and comparing raw created_at
  -- would admit an hour the totals exclude.
  AND task_usage_hour_bucket(tu.created_at) >= sqlc.arg('since')::timestamptz
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
  AND (
      sqlc.arg('squad_scope')::text = ''
      OR (sqlc.arg('squad_scope')::text = 'standalone' AND COALESCE(atq.usage_squad_id, atq.squad_id) IS NULL)
      OR (sqlc.arg('squad_scope')::text = 'squad' AND COALESCE(atq.usage_squad_id, atq.squad_id) = sqlc.narg('squad_id')::uuid)
  )
  AND COALESCE(i.workspace_id, cs.workspace_id, ap.workspace_id, CASE WHEN atq.doc_id IS NOT NULL THEN atq.workspace_id END) IS NOT NULL
  AND COALESCE(i.workspace_id, cs.workspace_id, ap.workspace_id, CASE WHEN atq.doc_id IS NOT NULL THEN atq.workspace_id END) <> sqlc.arg('workspace_id')
GROUP BY DATE(task_usage_hour_bucket(tu.created_at) AT TIME ZONE sqlc.arg('tz')::text), LOWER(tu.provider), tu.model
ORDER BY DATE(task_usage_hour_bucket(tu.created_at) AT TIME ZONE sqlc.arg('tz')::text) DESC, LOWER(tu.provider), tu.model;

-- name: ListDashboardSharedUsageByAgent :many
-- Per-(agent, provider, model) shared usage, the by-agent counterpart of
-- ListDashboardSharedUsageDaily. Same derivation, same subset/approximation
-- semantics (see that query).
--
-- The handler attaches this AFTER `foldRestrictedUsageByAgent`, folding rows
-- of restricted agents onto `__restricted_agents__` itself; that keeps the
-- community fold untouched while the folded bucket still carries the shared
-- segment and "folded bucket + visible agents = workspace total" holds.
SELECT
    atq.agent_id,
    LOWER(tu.provider) AS provider,
    tu.model,
    COUNT(DISTINCT tu.task_id)::int AS shared_task_count,
    SUM(tu.input_tokens)::bigint    AS shared_input_tokens,
    SUM(tu.output_tokens)::bigint   AS shared_output_tokens,
    SUM(tu.cache_read_tokens)::bigint  AS shared_cache_read_tokens,
    SUM(tu.cache_write_tokens)::bigint AS shared_cache_write_tokens
FROM task_usage tu
JOIN agent_task_queue atq ON atq.id = tu.task_id
JOIN agent a ON a.id = atq.agent_id
LEFT JOIN issue i ON i.id = atq.issue_id
LEFT JOIN chat_session cs ON cs.id = atq.chat_session_id
-- Third attribution key (spec AR-2): a run_only autopilot run has no issue and
-- no chat session; the autopilot names the workspace whose context it ran in.
LEFT JOIN autopilot_run apr ON apr.id = atq.autopilot_run_id
LEFT JOIN autopilot ap ON ap.id = apr.autopilot_id
-- Doc discussions pin the receiver on the task, including after doc deletion.
WHERE a.workspace_id = sqlc.arg('workspace_id')
  AND atq.runtime_id IS NOT NULL
  AND task_usage_hour_bucket(tu.created_at) >= sqlc.arg('since')::timestamptz
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
  AND (
      sqlc.arg('squad_scope')::text = ''
      OR (sqlc.arg('squad_scope')::text = 'standalone' AND COALESCE(atq.usage_squad_id, atq.squad_id) IS NULL)
      OR (sqlc.arg('squad_scope')::text = 'squad' AND COALESCE(atq.usage_squad_id, atq.squad_id) = sqlc.narg('squad_id')::uuid)
  )
  AND COALESCE(i.workspace_id, cs.workspace_id, ap.workspace_id, CASE WHEN atq.doc_id IS NOT NULL THEN atq.workspace_id END) IS NOT NULL
  AND COALESCE(i.workspace_id, cs.workspace_id, ap.workspace_id, CASE WHEN atq.doc_id IS NOT NULL THEN atq.workspace_id END) <> sqlc.arg('workspace_id')
GROUP BY atq.agent_id, LOWER(tu.provider), tu.model
ORDER BY atq.agent_id, LOWER(tu.provider), tu.model;

-- name: GetDashboardUnattributedUsage :one
-- Runs in the window whose cost attribution is unknown: the queue's
-- `runtime_id` is NULL (a runtime was deleted and the history was unbound,
-- migration 251) or points at an `agent_runtime` row that no longer exists.
-- Such a run contributes no cost to any workspace (`task_usage_hourly` rows
-- with a missing runtime are excluded from the cost FILTERs in
-- `task_usage.sql`), so the dashboard reports them separately instead of
-- silently dropping the tokens.
--
-- Deliberately no amount column: there is no cost to attribute, so this
-- endpoint is safe for every workspace member (it is a notice, not a bill).
-- COUNT(DISTINCT task_id) matches the "runs" wording; one run with several
-- usage rows (one per model) is still one run.
SELECT
    COUNT(DISTINCT tu.task_id)::int AS task_count,
    COALESCE(SUM(tu.input_tokens), 0)::bigint        AS input_tokens,
    COALESCE(SUM(tu.output_tokens), 0)::bigint       AS output_tokens,
    COALESCE(SUM(tu.cache_read_tokens), 0)::bigint   AS cache_read_tokens,
    COALESCE(SUM(tu.cache_write_tokens), 0)::bigint  AS cache_write_tokens
FROM task_usage tu
JOIN agent_task_queue atq ON atq.id = tu.task_id
JOIN agent a ON a.id = atq.agent_id
LEFT JOIN issue i ON i.id = atq.issue_id
LEFT JOIN agent_runtime rt ON rt.id = atq.runtime_id
WHERE a.workspace_id = sqlc.arg('workspace_id')
  AND rt.id IS NULL
  AND task_usage_hour_bucket(tu.created_at) >= sqlc.arg('since')::timestamptz
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
  AND (
      sqlc.arg('squad_scope')::text = ''
      OR (sqlc.arg('squad_scope')::text = 'standalone' AND COALESCE(atq.usage_squad_id, atq.squad_id) IS NULL)
      OR (sqlc.arg('squad_scope')::text = 'squad' AND COALESCE(atq.usage_squad_id, atq.squad_id) = sqlc.narg('squad_id')::uuid)
  );
