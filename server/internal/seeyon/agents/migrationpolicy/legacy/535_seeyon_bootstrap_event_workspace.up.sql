CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_bootstrap_event_workspace ON seeyon_agent_bootstrap_event(workspace_id,created_at DESC);
