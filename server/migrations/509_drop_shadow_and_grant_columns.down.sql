-- Re-add the columns so a pre-change binary can start against a rolled-back
-- schema. The deleted shadow rows and grant ids do not come back.
ALTER TABLE agent ADD COLUMN IF NOT EXISTS source_grant_id UUID;
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS grant_id UUID;
