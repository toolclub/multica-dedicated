ALTER TABLE seeyon_workflow_operation DROP COLUMN IF EXISTS dispatch_epoch;
ALTER TABLE seeyon_workflow_run DROP COLUMN IF EXISTS dispatch_epoch;
ALTER TABLE seeyon_workflow_node DROP COLUMN IF EXISTS dispatch_epoch;
