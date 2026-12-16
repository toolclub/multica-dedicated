CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_grant
    ON agent_task_queue(grant_id) WHERE grant_id IS NOT NULL;
