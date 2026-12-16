-- Rollback: drop the workspace-delete sweep index. The concurrent build gets
-- its own statement, matching the up migration.
DROP INDEX CONCURRENTLY IF EXISTS idx_agent_task_queue_workspace_id_keyset;
