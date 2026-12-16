CREATE OR REPLACE VIEW seeyon_memory_upload_target AS
SELECT a.id::text AS agent_id,a.owner_id::text AS owner_id,a.workspace_id::text AS workspace_id,
 rt.id::text AS runtime_id,rt.daemon_id,rt.metadata->>'memory_extraction_route' AS route,(rt.status='online' AND COALESCE(rt.last_seen_at>now()-interval '5 minutes',false)) AS online,COALESCE(a.model,'')::text AS model,
 COALESCE((rt.metadata->'capabilities' ? 'seeyon-upload-archive-v1') AND (rt.metadata->'capabilities' ? 'seeyon-upload-coverage-v1'),false) AS archive_supported
FROM agent a JOIN agent_runtime rt ON rt.id=a.runtime_id AND rt.workspace_id=a.workspace_id AND rt.owner_id=a.owner_id
JOIN member m ON m.workspace_id=a.workspace_id AND m.user_id=a.owner_id
WHERE a.kind='user' AND a.archived_at IS NULL AND rt.runtime_mode='local' AND rt.profile_id IS NULL
 AND rt.provider IN ('claude','codex','pi') AND rt.daemon_id<>'' AND rt.metadata->>'memory_extraction_route' ~ '^[a-f0-9]{64}$'
 AND rt.metadata->'capabilities' ? 'seeyon-upload-extraction-v1' AND rt.metadata->'capabilities' ? 'seeyon-memory-extraction-v1'
 AND COALESCE(a.custom_env,'{}'::jsonb) IN ('{}'::jsonb,'null'::jsonb)
 AND COALESCE(a.custom_args,'[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb);
