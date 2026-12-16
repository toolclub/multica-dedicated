CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_agent_operation_session_idx ON seeyon_agent_operation ((data->>'session_id'), (data->'context'->>'executor_id'), created_at DESC);
