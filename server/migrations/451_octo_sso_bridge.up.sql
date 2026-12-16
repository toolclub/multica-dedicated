-- Octo SSO bridge: maps Octo Web login identities to Multica members.
-- by AI.Coding: this table is deliberately separate from channel_user_binding,
-- which is scoped to per-agent Bot installations.
CREATE TABLE octo_sso_user_binding (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id     UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    multica_user_id  UUID NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    octo_uid         TEXT NOT NULL,
    octo_space_id    TEXT NOT NULL,
    bound_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, octo_uid),
    UNIQUE (workspace_id, multica_user_id)
);

CREATE INDEX idx_octo_sso_user_binding_user
    ON octo_sso_user_binding(multica_user_id, workspace_id);

CREATE INDEX idx_octo_sso_user_binding_space
    ON octo_sso_user_binding(octo_space_id, octo_uid);
