ALTER TABLE seeyon_workflow_task_snapshot
 DROP COLUMN IF EXISTS proposal_plan_hash,
 DROP COLUMN IF EXISTS proposal_revision;
