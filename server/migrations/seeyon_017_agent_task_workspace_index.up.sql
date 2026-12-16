-- Seeyon-only. Workspace-scoped run history, per-agent activity and the
-- workspace snapshot all start with the run's workspace, so the composite keeps
-- them on one index instead of re-deriving from the context columns.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_workspace_agent_created
ON agent_task_queue (workspace_id, agent_id, created_at DESC, id DESC);
