CREATE TABLE IF NOT EXISTS seeyon_agent_bootstrap_version (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    version text NOT NULL,
    package_sha256 text NOT NULL,
    content bytea NOT NULL,
    source text NOT NULL,
    source_commit text NOT NULL DEFAULT '',
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_agent_bootstrap_default (
    workspace_id uuid NOT NULL,
    version_id uuid NOT NULL,
    updated_by uuid,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_agent_bootstrap_event (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    version_id uuid NOT NULL,
    previous_version_id uuid,
    action text NOT NULL,
    actor_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_agent_bootstrap_legacy_pin (
    operation_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    version_id uuid NOT NULL
);
