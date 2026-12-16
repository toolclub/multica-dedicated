-- 回滚：移除共享治理的三列与取值约束。
ALTER TABLE agent_workspace_share
    DROP CONSTRAINT IF EXISTS agent_workspace_share_status_check;

ALTER TABLE agent_workspace_share
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS decided_by,
    DROP COLUMN IF EXISTS decided_at;
