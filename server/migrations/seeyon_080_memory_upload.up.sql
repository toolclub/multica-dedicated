CREATE TABLE seeyon_memory_upload (
 id text PRIMARY KEY, workspace_id text NOT NULL, owner_id text NOT NULL, agent_id text NOT NULL,
 request_id text NOT NULL, fingerprint text NOT NULL, filename text NOT NULL, path text NOT NULL,
 content text NOT NULL, runtime_id text NOT NULL, daemon_id text NOT NULL, route text NOT NULL, model text NOT NULL,
 status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','completed','failed')),
 attempts integer NOT NULL DEFAULT 0, available_at timestamptz NOT NULL DEFAULT now(),
 claim_token text NOT NULL DEFAULT '', report_digest text NOT NULL DEFAULT '', error_code text NOT NULL DEFAULT '',
 result_ids text[] NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE VIEW seeyon_memory_upload_target AS
SELECT a.id::text AS agent_id,a.owner_id::text AS owner_id,a.workspace_id::text AS workspace_id,
 rt.id::text AS runtime_id,rt.daemon_id,rt.metadata->>'memory_extraction_route' AS route,(rt.status='online' AND COALESCE(rt.last_seen_at>now()-interval '5 minutes',false)) AS online,COALESCE(a.model,'')::text AS model
FROM agent a JOIN agent_runtime rt ON rt.id=a.runtime_id AND rt.workspace_id=a.workspace_id AND rt.owner_id=a.owner_id
JOIN member m ON m.workspace_id=a.workspace_id AND m.user_id=a.owner_id
WHERE a.kind='user' AND a.archived_at IS NULL AND rt.runtime_mode='local' AND rt.profile_id IS NULL
 AND rt.provider IN ('claude','codex') AND rt.daemon_id<>'' AND rt.metadata->>'memory_extraction_route' ~ '^[a-f0-9]{64}$'
 AND rt.metadata->'capabilities' ? 'seeyon-upload-extraction-v1' AND rt.metadata->'capabilities' ? 'seeyon-memory-extraction-v1'
 AND COALESCE(a.custom_env,'{}'::jsonb) IN ('{}'::jsonb,'null'::jsonb)
 AND COALESCE(a.custom_args,'[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb);
CREATE VIEW seeyon_memory_upload_info AS
 SELECT j.id,j.agent_id,j.workspace_id,j.owner_id,j.request_id,j.filename,j.path,j.status,j.error_code,j.result_ids,j.created_at,j.updated_at,
 CASE WHEN j.status<>'queued' THEN '' WHEN t.agent_id IS NULL THEN 'runtime_required' WHEN j.runtime_id='' THEN 'manual_start' WHEN j.runtime_id<>t.runtime_id OR j.daemon_id<>t.daemon_id OR j.model<>t.model OR j.route<>t.route THEN 'runtime_changed' WHEN NOT t.online THEN 'runtime_offline' ELSE 'runtime_idle' END::text AS waiting_reason
 FROM seeyon_memory_upload j LEFT JOIN seeyon_memory_upload_target t USING(workspace_id,owner_id,agent_id);
