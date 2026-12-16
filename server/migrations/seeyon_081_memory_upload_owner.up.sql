CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_memory_upload_owner_idx ON seeyon_memory_upload(workspace_id,owner_id,agent_id,request_id,created_at);
