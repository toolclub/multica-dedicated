CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_source_grant
    ON agent(source_grant_id) WHERE source_grant_id IS NOT NULL;
