ALTER TABLE seeyon_workspace_file_operation ADD COLUMN IF NOT EXISTS memory_captured_at timestamptz;

-- Keep older writers compatible while an instance is rolling forward.
CREATE OR REPLACE FUNCTION seeyon_set_memory_sync_capture() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.data->'input'->>'action' = 'memory_sync' THEN
        NEW.memory_captured_at := (NEW.data->'memory_bundle'->>'captured_at')::timestamptz;
    END IF;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS seeyon_set_memory_sync_capture ON seeyon_workspace_file_operation;
CREATE TRIGGER seeyon_set_memory_sync_capture BEFORE INSERT ON seeyon_workspace_file_operation
FOR EACH ROW EXECUTE FUNCTION seeyon_set_memory_sync_capture();
