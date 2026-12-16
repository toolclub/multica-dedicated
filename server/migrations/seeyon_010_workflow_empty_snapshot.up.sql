-- An enabled workspace freezes the absence of a reference on first dispatch.
-- Workspace identity also permits tenant cleanup of these document-free rows.
ALTER TABLE seeyon_workflow_task_snapshot ALTER COLUMN document_id DROP NOT NULL;
ALTER TABLE seeyon_workflow_task_snapshot ADD COLUMN IF NOT EXISTS workspace_id uuid;
