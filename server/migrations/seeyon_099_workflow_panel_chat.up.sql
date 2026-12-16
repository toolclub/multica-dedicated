CREATE TABLE IF NOT EXISTS seeyon_workflow_panel_chat (
    chat_session_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    document_id uuid NOT NULL,
    issue_id uuid NOT NULL
);
