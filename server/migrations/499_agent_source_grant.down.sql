ALTER TABLE agent_workspace_grant DROP COLUMN IF EXISTS grantee_runtime_id;
ALTER TABLE agent DROP COLUMN IF EXISTS source_grant_id;
