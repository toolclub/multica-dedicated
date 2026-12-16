-- Simplified sharing removes the grant/shadow machinery (spec: the receiving
-- workspace is read-only because there is only ONE definition row).
--
-- Shadow rows were per-grantee COPIES materialized by the old design; they
-- must go before the column that identifies them, or they would linger as
-- orphaned agents in the receiving workspaces. Old grant/share data is not
-- migrated (user decision). by AI.Coding
DELETE FROM agent WHERE source_grant_id IS NOT NULL;
ALTER TABLE agent DROP COLUMN IF EXISTS source_grant_id;
ALTER TABLE agent_task_queue DROP COLUMN IF EXISTS grant_id;
