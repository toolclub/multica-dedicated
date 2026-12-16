CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS seeyon_workflow_issue_idx ON seeyon_workflow_document (issue_id) WHERE deleted_at IS NULL AND issue_id IS NOT NULL;
