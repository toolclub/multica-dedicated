-- A workspace is shared an agent at most once.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_agent_workspace_share
    ON agent_workspace_share(agent_id, workspace_id);
