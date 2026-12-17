-- A template editor is scoped by the document alone. Existing instance
-- conversations keep their parent issue binding.
ALTER TABLE seeyon_workflow_panel_chat ALTER COLUMN issue_id DROP NOT NULL;
