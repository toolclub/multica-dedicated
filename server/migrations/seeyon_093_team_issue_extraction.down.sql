CREATE OR REPLACE FUNCTION seeyon_enqueue_memory_extraction() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE seeyon_agent_memory_extraction j SET status='pending', available_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE j.task_id=NEW.id AND j.status='prepared' AND EXISTS (
  SELECT 1 FROM seeyon_memory_extraction_source p WHERE p.task_id=NEW.id
 );
 RETURN NULL;
END
$$;

DROP VIEW IF EXISTS seeyon_memory_extraction_input;
DROP VIEW IF EXISTS seeyon_memory_team_issue;
ALTER TABLE seeyon_agent_memory_extraction DROP COLUMN IF EXISTS contributor_id;
