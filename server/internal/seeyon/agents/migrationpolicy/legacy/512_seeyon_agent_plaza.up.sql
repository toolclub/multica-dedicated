CREATE TABLE IF NOT EXISTS seeyon_agent_listing (
    id uuid NOT NULL,
    owner_id uuid NOT NULL,
    source_workspace_id uuid NOT NULL,
    source_agent_id uuid NOT NULL,
    author text NOT NULL,
    name text NOT NULL,
    name_key text NOT NULL,
    description text NOT NULL,
    role text NOT NULL DEFAULT 'general',
    product_line text NOT NULL,
    latest_release_id uuid,
    version integer NOT NULL DEFAULT 0,
    withdrawn_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_agent_release (
    id uuid NOT NULL,
    listing_id uuid NOT NULL,
    version integer NOT NULL,
    package_sha256 text NOT NULL,
    package_content bytea NOT NULL,
    requirements jsonb NOT NULL,
    file_count integer NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_agent_operation (
    id uuid NOT NULL,
    owner_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    request_key text NOT NULL,
    kind text NOT NULL,
    state text NOT NULL,
    data jsonb NOT NULL,
    secret_ciphertext bytea,
    secret_expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS seeyon_agent_installation (
    agent_id uuid NOT NULL,
    operation_id uuid NOT NULL,
    owner_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    runtime_id uuid NOT NULL,
    daemon_id text NOT NULL,
    local_root text NOT NULL,
    release_id uuid NOT NULL,
    package_sha256 text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
