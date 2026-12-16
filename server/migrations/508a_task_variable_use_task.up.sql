CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_variable_use_task
    ON task_variable_use(task_id);
