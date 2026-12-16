CREATE TABLE IF NOT EXISTS seeyon_agent_workspace_link (
    agent_id text NOT NULL,
    workspace_id text NOT NULL,
    owner_id text NOT NULL,
    runtime_id text NOT NULL,
    daemon_id text NOT NULL,
    local_root text NOT NULL,
    generation text NOT NULL,
    snapshot jsonb,
    snapshot_order timestamptz
);
