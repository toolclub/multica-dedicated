CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_memory_upload_ready_idx ON seeyon_memory_upload(agent_id,available_at,id) WHERE status IN ('queued','running');
