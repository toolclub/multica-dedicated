CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_workspace_file_operation_pending ON seeyon_workspace_file_operation (runtime_id, created_at) WHERE status IN ('pending', 'running');
