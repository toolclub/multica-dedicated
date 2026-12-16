CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_workflow_workspace_idx ON seeyon_workflow_document (workspace_id, kind, updated_at DESC);
