CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS seeyon_workflow_chat_idx ON seeyon_workflow_document (chat_session_id) WHERE deleted_at IS NULL AND chat_session_id IS NOT NULL;
