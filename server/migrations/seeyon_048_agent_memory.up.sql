CREATE TABLE IF NOT EXISTS seeyon_agent_memory (
 id uuid NOT NULL,
 workspace_id uuid NOT NULL,
 scope text NOT NULL CHECK (scope IN ('listing','agent')),
 scope_id uuid NOT NULL,
 data jsonb NOT NULL,
 checksum text NOT NULL,
 deleted boolean NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_agent_memory_delivery (
 task_id uuid NOT NULL,
 workspace_id uuid NOT NULL,
 agent_id uuid NOT NULL,
 data jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
