-- Existing references keep their previous behavior; newly created references
-- require a project before they can be applied or bound to an Issue.
ALTER TABLE seeyon_workflow_document
 ADD COLUMN IF NOT EXISTS project_required boolean NOT NULL DEFAULT false;
