CREATE TABLE IF NOT EXISTS seeyon_agent_app_binding (
 workspace_id uuid NOT NULL, agent_id uuid NOT NULL, app_id text NOT NULL,
 revision bigint NOT NULL DEFAULT 1, data jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
