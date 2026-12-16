CREATE TABLE IF NOT EXISTS seeyon_execution_lease (
    task_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    runtime_id uuid NOT NULL,
    dispatched_at timestamptz NOT NULL,
    authorization_epoch uuid,
    renewed_at timestamptz,
    expires_at timestamptz NOT NULL,
    first_expired_at timestamptz,
    state text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'stop_pending', 'stopped')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
