CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_workspace_grant_grantee
    ON agent_workspace_grant(grantee_workspace_id, status);
