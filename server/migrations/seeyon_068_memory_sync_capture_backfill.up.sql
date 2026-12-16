-- Capture timestamps are server-generated RFC3339 values on all sync requests.
-- Run separately from the new column's DDL so the backfill holds no exclusive table lock.
UPDATE seeyon_workspace_file_operation
SET memory_captured_at = (data->'memory_bundle'->>'captured_at')::timestamptz
WHERE memory_captured_at IS NULL AND data->'input'->>'action' = 'memory_sync';
