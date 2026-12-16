DROP VIEW IF EXISTS seeyon_memory_detail_read;
ALTER TABLE seeyon_agent_memory DROP COLUMN IF EXISTS last_used_at, DROP COLUMN IF EXISTS last_confirmed_at;
