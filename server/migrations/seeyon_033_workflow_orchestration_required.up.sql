ALTER TABLE seeyon_workflow_document ADD COLUMN IF NOT EXISTS orchestration_required boolean NOT NULL DEFAULT false;
ALTER TABLE seeyon_workflow_document ALTER COLUMN orchestration_required SET DEFAULT true;
