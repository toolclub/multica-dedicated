DROP TRIGGER IF EXISTS seeyon_set_memory_sync_capture ON seeyon_workspace_file_operation;
DROP FUNCTION IF EXISTS seeyon_set_memory_sync_capture();
ALTER TABLE seeyon_workspace_file_operation DROP COLUMN IF EXISTS memory_captured_at;
