DROP TRIGGER IF EXISTS trg_clear_runtime_credential_overlay ON agent_task_queue;
DROP FUNCTION IF EXISTS clear_runtime_credential_overlay_on_terminal_state();
ALTER TABLE agent_task_queue DROP COLUMN IF EXISTS runtime_credential_overlay;
