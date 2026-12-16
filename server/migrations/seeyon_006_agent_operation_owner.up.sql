CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_agent_operation_owner_created ON seeyon_agent_operation (owner_id, created_at DESC);
