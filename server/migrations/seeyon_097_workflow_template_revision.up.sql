ALTER TABLE seeyon_workflow_document
    ADD COLUMN IF NOT EXISTS source_template_revision integer;
