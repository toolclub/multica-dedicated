-- name: SeeyonMemoryProjectConflict :one
-- Both pointers can survive a project change independently. For old deliveries,
-- unchanged canonical rows can prove their original scope; otherwise fail closed.
SELECT EXISTS (
 SELECT 1 FROM seeyon_agent_memory_delivery d JOIN agent_task_queue t
   ON t.id=d.task_id AND t.agent_id=d.agent_id AND t.workspace_id=d.workspace_id
 WHERE d.workspace_id=sqlc.arg(workspace_id)::text::uuid AND d.agent_id=sqlc.arg(agent_id)::text::uuid
 AND (d.task_id=NULLIF(sqlc.arg(task_id)::text,'')::uuid
      OR t.session_id=NULLIF(sqlc.arg(prior_session)::text,'')
      OR t.work_dir=NULLIF(sqlc.arg(prior_workdir)::text,''))
 AND CASE WHEN d.data ? 'scoped_project_id' THEN
      d.data->>'scoped_project_id' NOT IN ('',sqlc.arg(project_id)::text)
 WHEN sqlc.arg(task_id)::text='' AND d.data->>'had_private'='true' THEN true
 ELSE EXISTS (
   SELECT 1 FROM jsonb_array_elements(COALESCE(d.data->'entries','[]'::jsonb)) e
   LEFT JOIN seeyon_agent_memory m ON m.id=(e->>'id')::uuid AND m.workspace_id=d.workspace_id
   WHERE m.id IS NULL OR m.updated_at>d.created_at OR
     COALESCE(m.data->>'project_id','') NOT IN ('',sqlc.arg(project_id)::text)
 ) END
) AS conflict;
