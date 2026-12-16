CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_execution_lease_pending ON seeyon_execution_lease (workspace_id, task_id) WHERE state = 'stop_pending';
