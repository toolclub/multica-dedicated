-- Personal variables (spec: personal-variable credentials).
--
-- A member's own free-named tokens/accounts, NOT bound to any workspace: the
-- same variable serves every workspace that member triggers a task in. The
-- name must be a legal environment variable name ([A-Z_][A-Z0-9_]*) because
-- the value is injected into the task process environment; the uppercase-only
-- rule keeps it unambiguous on case-insensitive Windows daemons.
--
-- Values are always secrets: ciphertext at rest, write-only over the API
-- (hint + timestamps only). by AI.Coding
CREATE TABLE user_variable (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL,
    name TEXT NOT NULL,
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
