-- Shared service accounts (spec P0-8): a workspace admin can mark one
-- credential per connector identity as the workspace's shared account. It
-- participates in dispatch ONLY as a fallback for agents whose requirement
-- sets shared_fallback = TRUE, and every use is audited with shared = TRUE.
-- No FKs per repo migration rules; cleanup happens in the workspace delete
-- chain.
CREATE TABLE workspace_connector_service_account (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    connector_identity TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('token', 'basic', 'oauth_ref')),
    ciphertext BYTEA NOT NULL CHECK (octet_length(ciphertext) > 0),
    hint TEXT NOT NULL DEFAULT '' CHECK (char_length(hint) <= 32),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
    expires_at TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
