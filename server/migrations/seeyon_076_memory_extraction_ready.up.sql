CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_memory_extraction_ready ON seeyon_agent_memory_extraction (runtime_id, available_at, task_id) WHERE status IN ('pending','retry','leased');
