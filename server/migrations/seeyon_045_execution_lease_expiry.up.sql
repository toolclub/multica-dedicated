CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_execution_lease_expiry ON seeyon_execution_lease (expires_at, task_id) WHERE state = 'active';
