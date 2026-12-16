ALTER TABLE seeyon_workflow_operation DROP COLUMN IF EXISTS plan_hash;
ALTER TABLE seeyon_workflow_execution DROP COLUMN IF EXISTS generation, DROP COLUMN IF EXISTS reason;
