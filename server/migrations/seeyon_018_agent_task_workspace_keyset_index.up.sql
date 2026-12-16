-- Seeyon-only. Keyset index for the workspace-delete task sweep.
--
-- Teardown deletes every agent_task_queue row whose run belongs to the
-- workspace being deleted (migration seeyon_016 made that a first-class
-- ownership path). The sweep pages with `WHERE workspace_id = $1 AND id > $2
-- ORDER BY id`; the history index seeyon_017 leads with workspace_id but then
-- orders by agent_id, so it cannot serve this order without sorting the
-- workspace's whole task set on every page.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_workspace_id_keyset
ON agent_task_queue (workspace_id, id);
