ALTER TABLE seeyon_workflow_execution ADD COLUMN IF NOT EXISTS generation bigint NOT NULL DEFAULT 1, ADD COLUMN IF NOT EXISTS reason text NOT NULL DEFAULT '';
ALTER TABLE seeyon_workflow_operation ADD COLUMN IF NOT EXISTS plan_hash text NOT NULL DEFAULT '';
UPDATE seeyon_workflow_operation SET plan_hash=COALESCE(payload->>'plan_hash','') WHERE plan_hash='';
