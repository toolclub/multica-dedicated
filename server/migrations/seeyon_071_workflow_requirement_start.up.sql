ALTER TABLE IF EXISTS seeyon_workflow_document ADD COLUMN IF NOT EXISTS requirement_start jsonb;
ALTER TABLE IF EXISTS seeyon_workflow_task_snapshot ADD COLUMN IF NOT EXISTS requirement_start jsonb;
