ALTER TABLE seeyon_memory_upload ADD COLUMN source_key text NOT NULL DEFAULT '', ADD COLUMN delta_counts jsonb;
CREATE TABLE seeyon_memory_upload_lineage (
 workspace_id text NOT NULL, owner_id text NOT NULL, agent_id text NOT NULL, source_key text NOT NULL,
 latest_job text NOT NULL DEFAULT '', head_job text NOT NULL DEFAULT '', last_filename text NOT NULL DEFAULT '',
 tree_key text NOT NULL DEFAULT '', manifest jsonb, result_ids text[] NOT NULL DEFAULT '{}',
 PRIMARY KEY(workspace_id,owner_id,agent_id,source_key)
);
CREATE OR REPLACE VIEW seeyon_memory_upload_info AS
 SELECT j.id,j.agent_id,j.workspace_id,j.owner_id,j.request_id,j.filename,j.path,j.status,j.error_code,j.result_ids,j.created_at,j.updated_at,
 CASE WHEN j.status<>'queued' THEN '' WHEN t.agent_id IS NULL OR (j.archive IS NOT NULL AND NOT t.archive_supported) THEN 'runtime_required' WHEN j.runtime_id='' THEN 'manual_start' WHEN j.runtime_id<>t.runtime_id OR j.daemon_id<>t.daemon_id OR j.model<>t.model OR j.route<>t.route THEN 'runtime_changed' WHEN NOT t.online THEN 'runtime_offline' ELSE 'runtime_idle' END::text AS waiting_reason, j.delta_counts
 FROM seeyon_memory_upload j LEFT JOIN seeyon_memory_upload_target t USING(workspace_id,owner_id,agent_id);
