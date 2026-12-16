-- Append-only audit: which credential each task used, per connector. Never
-- contains the secret itself.
CREATE TABLE task_connector_credential_use (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id UUID NOT NULL,
    connector_identity TEXT NOT NULL,
    user_id UUID NOT NULL,
    credential_id UUID NOT NULL,
    shared BOOLEAN NOT NULL DEFAULT FALSE,
    used_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
