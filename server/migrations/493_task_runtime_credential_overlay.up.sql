-- Per-task connector credentials computed at dispatch time, layered into the
-- execution environment by the daemon claim handler. Cleared on terminal
-- states by the trigger below so the queue never holds live secrets beyond
-- the run. Same pattern as runtime_mcp_overlay (migration 128).
ALTER TABLE agent_task_queue
    ADD COLUMN runtime_credential_overlay JSONB NULL;

COMMENT ON COLUMN agent_task_queue.runtime_credential_overlay IS
    'Per-task connector credentials computed at dispatch from the initiator user''s active credentials. Cleared after task completes via trigger.';

CREATE OR REPLACE FUNCTION clear_runtime_credential_overlay_on_terminal_state()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.status IN ('completed', 'failed', 'cancelled')
       AND OLD.status IS DISTINCT FROM NEW.status
       AND NEW.runtime_credential_overlay IS NOT NULL THEN
        NEW.runtime_credential_overlay := NULL;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_clear_runtime_credential_overlay ON agent_task_queue;
CREATE TRIGGER trg_clear_runtime_credential_overlay
    BEFORE UPDATE OF status ON agent_task_queue
    FOR EACH ROW
    EXECUTE FUNCTION clear_runtime_credential_overlay_on_terminal_state();
