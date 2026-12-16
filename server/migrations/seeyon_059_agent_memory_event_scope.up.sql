CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_agent_memory_event_scope ON seeyon_agent_memory_event (workspace_id, scope, scope_id, created_at DESC, id DESC);
