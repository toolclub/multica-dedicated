CREATE TABLE IF NOT EXISTS seeyon_workspace_file_operation (
    id text NOT NULL,
    owner_id text NOT NULL,
    workspace_id text NOT NULL,
    agent_id text NOT NULL,
    runtime_id text NOT NULL,
    daemon_id text NOT NULL,
    status text NOT NULL,
    data jsonb NOT NULL,
    claim_token text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
