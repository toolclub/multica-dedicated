CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_agent_memory_delivery_uncompacted ON seeyon_agent_memory_delivery (created_at, task_id) WHERE compacted_at IS NULL;
