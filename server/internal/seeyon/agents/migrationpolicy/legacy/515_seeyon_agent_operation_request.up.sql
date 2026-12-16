CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS seeyon_agent_operation_request_unique ON seeyon_agent_operation (owner_id, request_key);
