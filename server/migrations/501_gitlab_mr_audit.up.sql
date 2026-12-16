-- Append-only audit of every server-proxied GitLab MR action (by AI.Coding):
-- which task, which action, against which project/MR, with which credential
-- (via task_connector_credential_use it correlates), outcome, and when.
-- Never stores the token.
CREATE TABLE gitlab_mr_audit (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id UUID NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('create', 'comment', 'view')),
    project TEXT NOT NULL,
    mr_iid INT,
    status_code INT NOT NULL,
    ok BOOLEAN NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
