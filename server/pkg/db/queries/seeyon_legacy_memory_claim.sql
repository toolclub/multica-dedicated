-- name: SeeyonLegacyMemoryClaim :one
WITH captured AS (
 SELECT d.data FROM seeyon_agent_memory_delivery d
 WHERE d.workspace_id=sqlc.arg(workspace_id)::text::uuid AND d.agent_id=sqlc.arg(agent_id)::text::uuid
 AND d.task_id=NULLIF(sqlc.arg(task_id)::text,'')::uuid
), prior AS (
 SELECT t.session_id, t.work_dir, d.data
 FROM agent_task_queue t
 LEFT JOIN seeyon_agent_memory_delivery d ON d.task_id=t.id AND d.workspace_id=t.workspace_id AND d.agent_id=t.agent_id
 WHERE t.workspace_id=sqlc.arg(workspace_id)::text::uuid AND t.agent_id=sqlc.arg(agent_id)::text::uuid
 AND ((t.session_id=NULLIF(sqlc.arg(prior_session)::text,''))
      OR (t.work_dir=NULLIF(sqlc.arg(prior_workdir)::text,'')))
)
SELECT EXISTS (SELECT 1 FROM captured) AS frozen,
 EXISTS (SELECT 1 FROM captured WHERE
   (sqlc.arg(include_private)::boolean AND data->'had_private'='true'::jsonb)
   OR EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(data->'entries','[]'::jsonb)) e
      WHERE e->>'scope' IS DISTINCT FROM 'agent' OR sqlc.arg(include_private)::boolean)) AS frozen_required,
 EXISTS (SELECT 1 FROM prior WHERE data->'had_private'='true'::jsonb
   OR jsonb_array_length(COALESCE(data->'entries','[]'::jsonb))>0) AS prior_required,
 ((sqlc.arg(prior_session)::text<>'' AND NOT EXISTS(SELECT 1 FROM prior WHERE session_id=sqlc.arg(prior_session)::text))
 OR (sqlc.arg(prior_workdir)::text<>'' AND NOT EXISTS(SELECT 1 FROM prior WHERE work_dir=sqlc.arg(prior_workdir)::text)))::boolean AS unknown_prior,
 EXISTS (SELECT 1 FROM seeyon_agent_memory m
   WHERE sqlc.arg(include_private)::boolean AND m.workspace_id=sqlc.arg(workspace_id)::text::uuid AND m.scope='agent'
   AND m.scope_id=sqlc.arg(agent_id)::text::uuid AND NOT m.deleted AND m.data->>'status'='active'
   AND EXISTS(SELECT 1 FROM agent a WHERE a.id=m.scope_id AND a.workspace_id=m.workspace_id AND a.owner_id::text=m.data->>'updated_by')
   AND COALESCE(m.data->>'project_id','') IN ('',sqlc.arg(project_id)::text)
   AND COALESCE(m.data->>'task_type','') IN ('',sqlc.arg(task_type)::text)
   AND NOT (m.data->>'source_type' IS NOT DISTINCT FROM 'auto_extracted'
     AND coalesce(m.data->>'project_id','')='' AND coalesce(m.data->>'source_basis','')<>'named_test'
     AND coalesce(m.data->>'content','') ~ sqlc.arg(relative_project)::text)) AS private_required;
