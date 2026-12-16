-- Runtime-editable instance settings (Seeyon customization).
--
-- Operator knobs (signup policy, signup allow-lists, workspace-creation gate)
-- historically came only from process env and took effect on restart. This table
-- lets a super admin override them at runtime. An ABSENT row means "inherit the
-- env/boot default", so an untouched instance — and every upstream deployment —
-- behaves exactly as before.
--
-- No inline PRIMARY KEY: the repo builds indexes on new tables with
-- CREATE [UNIQUE] INDEX CONCURRENTLY in their own single-statement migrations
-- (504 adds the unique index, 505 adopts it as the primary key).
--
-- value is JSONB so a bool and a string[] share one shape without a column per
-- setting. updated_by is informational only, no FK (repo rule).
CREATE TABLE IF NOT EXISTS instance_config (
    key        text NOT NULL,
    value      jsonb NOT NULL,
    updated_by uuid,
    updated_at timestamptz NOT NULL DEFAULT now()
);

COMMENT ON TABLE instance_config IS
    'Super-admin-managed instance settings. An absent key means inherit the env/boot default.';
