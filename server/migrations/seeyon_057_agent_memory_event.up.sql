CREATE TABLE IF NOT EXISTS seeyon_agent_memory_event (
 id uuid NOT NULL,
 workspace_id uuid NOT NULL,
 scope text NOT NULL CHECK (scope IN ('listing','agent')),
 scope_id uuid NOT NULL,
 memory_id uuid NOT NULL,
 actor_id uuid NOT NULL,
 action text NOT NULL CHECK (action IN ('created','updated','deleted')),
 title text NOT NULL,
 entry_status text NOT NULL,
 previous_checksum text NOT NULL,
 checksum text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
