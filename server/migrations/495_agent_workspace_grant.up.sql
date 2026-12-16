-- Cross-workspace agent sharing (by AI.Coding): workspace A grants its agent
-- to workspace B at a pinned revision; B accepts and runs it locally with its
-- own runtime/repos and its members' own credentials. No foreign keys per
-- repo convention — grants reference agents/workspaces/users by UUID and the
-- application validates them.
CREATE TABLE agent_workspace_grant (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    agent_id UUID NOT NULL,
    grantee_workspace_id UUID NOT NULL,
    granted_by UUID NOT NULL,
    accepted_by UUID,
    pinned_agent_revision BIGINT NOT NULL CHECK (pinned_agent_revision > 0),
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'active', 'revoked', 'rejected')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (agent_id, grantee_workspace_id)
);

-- Revision 1 is created at publish; every publish-after-update appends a new
-- immutable revision. B stays on its pinned revision until it accepts the new
-- one, so an upstream edit can never change a running import mid-flight.
CREATE TABLE agent_import_revision (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    grant_id UUID NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    agent_snapshot JSONB NOT NULL CHECK (jsonb_typeof(agent_snapshot) = 'object'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (grant_id, revision)
);

-- B maps each connector identity A declared onto B's own instance URL, so
-- invocations resolve against B's systems, never A's.
CREATE TABLE workspace_connector_mapping (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    grant_id UUID NOT NULL,
    connector_identity TEXT NOT NULL,
    mapped_instance_url TEXT NOT NULL CHECK (mapped_instance_url <> ''),
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (grant_id, connector_identity)
);
