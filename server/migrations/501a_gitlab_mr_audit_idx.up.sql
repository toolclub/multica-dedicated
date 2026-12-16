CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gitlab_mr_audit_task
    ON gitlab_mr_audit(task_id);
