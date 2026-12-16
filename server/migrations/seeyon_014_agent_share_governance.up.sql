-- Seeyon-only. 跨工作区共享治理：共享记录状态与决策留痕。
--
-- status: active（分享即生效）/ rejected（接收方软拒绝，发布方可再次分享）
-- decided_by / decided_at: 最近一次拒绝或解除的操作者与时间（规格 FR2/FR18）
ALTER TABLE agent_workspace_share
    ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'active',
    ADD COLUMN IF NOT EXISTS decided_by UUID,
    ADD COLUMN IF NOT EXISTS decided_at TIMESTAMPTZ;

-- 存量回填：历史记录一律视为生效（列已有默认值，这里保证被条件跳过的库也一致）
UPDATE agent_workspace_share SET status = 'active' WHERE status IS NULL;

-- 取值约束：只有两种状态。用 DO 块保证迁移可重复执行。
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'agent_workspace_share_status_check'
    ) THEN
        ALTER TABLE agent_workspace_share
            ADD CONSTRAINT agent_workspace_share_status_check
            CHECK (status IN ('active', 'rejected'));
    END IF;
END $$;

COMMENT ON COLUMN agent_workspace_share.status IS
    'active = 分享即生效；rejected = 接收方软拒绝（可再次分享，可解除）';
COMMENT ON COLUMN agent_workspace_share.decided_by IS
    '最近一次拒绝/解除的操作者；未决策为 NULL';
