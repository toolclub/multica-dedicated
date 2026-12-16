-- Personal connector credentials: one active row per (user, connector
-- identity). Keyed by provider@host rather than workspace so the same
-- credential serves every workspace that can reach the same external system.
CREATE TABLE user_connector_credential (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL,
    connector_identity TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('token', 'basic', 'oauth_ref')),
    ciphertext BYTEA NOT NULL CHECK (octet_length(ciphertext) > 0),
    hint TEXT NOT NULL DEFAULT '' CHECK (char_length(hint) <= 32),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
    version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    expires_at TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
