-- Instance-level super administrator flag (Seeyon customization; MUL-* upstream
-- has no platform-admin concept, every role is workspace-scoped).
--
-- A super admin may enter every workspace without a `member` row and sees every
-- workspace in GET /api/workspaces. The flag is intentionally NOT a role in
-- `member`: it is a property of the account, not of one workspace.
--
-- Provisioning: no self-service path. Operators set the flag directly, or the
-- server promotes an account whose email appears in SUPER_ADMIN_EMAILS at auth
-- time (see handler.ensureSuperAdmin). Default false keeps every existing
-- account and every upstream deployment unchanged.
ALTER TABLE "user"
    ADD COLUMN is_super_admin BOOLEAN NOT NULL DEFAULT false;

COMMENT ON COLUMN "user".is_super_admin IS
    'Instance-level super administrator: bypasses workspace membership gates and sees every workspace. Default false.';
