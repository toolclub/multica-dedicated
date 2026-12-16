ALTER TABLE seeyon_workflow_document
 ADD COLUMN IF NOT EXISTS project_id uuid,
 ADD COLUMN IF NOT EXISTS project_locked boolean NOT NULL DEFAULT false;
UPDATE seeyon_workflow_document d SET project_id=i.project_id, project_locked=true
 FROM issue i WHERE d.issue_id=i.id AND d.workspace_id=i.workspace_id AND d.kind='reference';
