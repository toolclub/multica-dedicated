CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_connector_credential_use_task
    ON task_connector_credential_use(task_id);
