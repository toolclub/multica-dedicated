DROP VIEW seeyon_memory_upload_info;
CREATE OR REPLACE VIEW seeyon_memory_upload_info AS
 SELECT j.id,j.agent_id,j.workspace_id,j.owner_id,j.request_id,j.filename,j.path,j.status,j.error_code,j.result_ids,j.created_at,j.updated_at,
 CASE WHEN j.status<>'queued' THEN '' WHEN t.agent_id IS NULL OR (j.archive IS NOT NULL AND NOT t.archive_supported) THEN 'runtime_required' WHEN j.runtime_id='' THEN 'manual_start' WHEN j.runtime_id<>t.runtime_id OR j.daemon_id<>t.daemon_id OR j.model<>t.model OR j.route<>t.route THEN 'runtime_changed' WHEN NOT t.online THEN 'runtime_offline' ELSE 'runtime_idle' END::text AS waiting_reason
 FROM seeyon_memory_upload j LEFT JOIN seeyon_memory_upload_target t USING(workspace_id,owner_id,agent_id);
DROP TABLE seeyon_memory_upload_lineage;
ALTER TABLE seeyon_memory_upload DROP COLUMN source_key, DROP COLUMN delta_counts;
