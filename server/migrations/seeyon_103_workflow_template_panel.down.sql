-- Keep users' chat history and all issue-bound panels on downgrade.
DELETE FROM seeyon_workflow_panel_chat WHERE issue_id IS NULL;
ALTER TABLE seeyon_workflow_panel_chat ALTER COLUMN issue_id SET NOT NULL;
