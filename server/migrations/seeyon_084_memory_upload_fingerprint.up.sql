CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_memory_upload_fingerprint_idx
 ON seeyon_memory_upload(workspace_id,owner_id,agent_id,fingerprint,created_at DESC,id)
 WHERE error_code<>'discarded';
