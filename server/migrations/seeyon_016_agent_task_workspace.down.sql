-- Rollback: the old read paths derive the workspace from the run's context
-- (issue / chat / autopilot) or the agent's home, exactly as before this
-- change, so the derivation trigger and the column can simply go.
DROP TRIGGER IF EXISTS set_agent_task_workspace ON agent_task_queue;
DROP FUNCTION IF EXISTS set_agent_task_workspace();
ALTER TABLE agent_task_queue DROP COLUMN IF EXISTS workspace_id;
