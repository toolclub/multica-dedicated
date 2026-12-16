CREATE TABLE IF NOT EXISTS seeyon_workflow_config (
 workspace_id uuid NOT NULL, enabled boolean NOT NULL DEFAULT false
);
CREATE TABLE IF NOT EXISTS seeyon_workflow_document (
 id uuid NOT NULL DEFAULT gen_random_uuid(), workspace_id uuid NOT NULL,
 kind text NOT NULL CHECK (kind IN ('template','reference')), owner_id uuid NOT NULL,
 name text NOT NULL, version integer NOT NULL DEFAULT 1,
 graph jsonb NOT NULL DEFAULT '{"nodes":[],"edges":[]}',
 active_revision integer, published boolean NOT NULL DEFAULT false,
 chat_session_id uuid, issue_id uuid, source_template_id uuid,
 deleted_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_workflow_revision (
 document_id uuid NOT NULL, revision integer NOT NULL, name text NOT NULL,
 graph jsonb NOT NULL, text text NOT NULL, summary text NOT NULL DEFAULT '',
 created_by uuid NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_workflow_task_snapshot (
 task_id uuid NOT NULL, document_id uuid NOT NULL, revision integer NOT NULL,
 text text NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
