-- Cross-workspace agent sharing: member credential destination audit.
-- by AI.Coding

-- name: ListWorkspaceCredentialUsage :many
-- Read-only audit of which of a workspace's members sent personal variable
-- NAMES to an agent owned by another workspace. The value itself is never
-- stored in task_variable_use, so it cannot leak here; this query also never
-- selects task content, titles or the publisher's task id.
--
-- Context attribution uses the same precedence as
-- ListAgentShareTaskUsage / ListAgentShareUsageCost: issue, else chat session,
-- else the autopilot or doc discussion that dispatched the run. A run_only autopilot task has
-- issue_id = NULL and only autopilot_run_id, so without the third key the
-- receiving workspace could never audit that exposure. Runs with no context at
-- all belong to no workspace and are not reported (same boundary as cost
-- attribution).
--
-- The agent-side inequality is what makes this an OUTBOUND audit: the agent
-- must belong to another workspace. `is_global` needs no separate branch — a global
-- agent still has its own agent.workspace_id, so a foreign one satisfies the
-- inequality while this workspace's own use (global or not) stays self-use and
-- does not appear.
--
-- used_at is the LATEST use of any variable by the task (design D2): one
-- dispatch writes all of its rows together, and the latest timestamp is the
-- one the list sorts by.
--
-- viewer_user_id is the member scope: NULL means "owner/admin, no member
-- filter"; a plain member passes their own user id and sees only their rows.
WITH task_use AS (
    SELECT u.task_id,
           max(u.used_at)::timestamptz AS used_at,
           u.user_id,
           COALESCE(array_agg(DISTINCT u.name ORDER BY u.name), '{}')::text[] AS names
    FROM task_variable_use u
    WHERE u.used_at >= sqlc.arg('since')::timestamptz
    GROUP BY u.task_id, u.user_id
)
SELECT task_use.task_id,
       task_use.used_at,
       task_use.user_id,
       q.agent_id,
       a.name AS agent_name,
       a.workspace_id AS publisher_workspace_id,
       task_use.names
FROM task_use
JOIN agent_task_queue q ON q.id = task_use.task_id
JOIN agent a ON a.id = q.agent_id
LEFT JOIN issue i ON i.id = q.issue_id
LEFT JOIN chat_session cs ON cs.id = q.chat_session_id
LEFT JOIN autopilot_run apr ON apr.id = q.autopilot_run_id
LEFT JOIN autopilot ap ON ap.id = apr.autopilot_id
-- Doc discussions pin the receiver on the task, including after doc deletion.
WHERE COALESCE(i.workspace_id, cs.workspace_id, ap.workspace_id, CASE WHEN q.doc_id IS NOT NULL THEN q.workspace_id END) = sqlc.arg('workspace_id')::uuid
  AND a.workspace_id <> sqlc.arg('workspace_id')::uuid
  AND (sqlc.narg('viewer_user_id')::uuid IS NULL
       OR task_use.user_id = sqlc.narg('viewer_user_id')::uuid)
ORDER BY task_use.used_at DESC, task_use.task_id DESC;
