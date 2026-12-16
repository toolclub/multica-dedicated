CREATE TABLE IF NOT EXISTS seeyon_workflow_execution (
 workspace_id uuid NOT NULL, document_id uuid NOT NULL,
 plan_hash text NOT NULL, graph jsonb NOT NULL, confirmed_by uuid NOT NULL,
 credential_sharing_confirmed boolean NOT NULL DEFAULT false,
 state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','paused','completed')),
 version bigint NOT NULL DEFAULT 1, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_workflow_node (
 workspace_id uuid NOT NULL, document_id uuid NOT NULL, node_id text NOT NULL,
 round integer NOT NULL DEFAULT 1, issue_id uuid, run_id uuid,
 state text NOT NULL DEFAULT 'waiting', reason text NOT NULL DEFAULT '',
 input_rounds jsonb NOT NULL DEFAULT '{}', accepted_run_id uuid,
 accepted_issue_revision bigint NOT NULL DEFAULT 0, dispatched_issue_revision bigint NOT NULL DEFAULT 0,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_workflow_operation (
 workspace_id uuid NOT NULL, document_id uuid NOT NULL, operation_key text NOT NULL,
 node_id text NOT NULL DEFAULT '', round integer NOT NULL DEFAULT 0, kind text NOT NULL,
 state text NOT NULL DEFAULT 'pending', payload jsonb NOT NULL,
 result jsonb, error text NOT NULL DEFAULT '', lease_until timestamptz,
 attempts integer NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_workflow_run (
 task_id uuid NOT NULL, workspace_id uuid NOT NULL, document_id uuid NOT NULL,
 node_id text NOT NULL, round integer NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
