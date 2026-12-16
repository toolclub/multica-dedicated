CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS seeyon_agent_app_binding_unique ON seeyon_agent_app_binding (workspace_id,agent_id,app_id);
