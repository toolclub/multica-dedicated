ALTER TABLE seeyon_workflow_task_snapshot
 ADD COLUMN IF NOT EXISTS proposal_revision integer,
 ADD COLUMN IF NOT EXISTS proposal_plan_hash text;
