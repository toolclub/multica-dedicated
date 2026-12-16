CREATE OR REPLACE FUNCTION seeyon_enqueue_memory_extraction() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO seeyon_agent_memory_extraction(task_id,agent_id,workspace_id,owner_id,runtime_id,daemon_id,model,provider,route)
 SELECT task_id,agent_id,workspace_id,owner_id,runtime_id,daemon_id,model,provider,route FROM seeyon_memory_extraction_source WHERE task_id=NEW.id
 ON CONFLICT(task_id) DO NOTHING;
 RETURN NULL;
END
$$;

DROP VIEW IF EXISTS seeyon_memory_extraction_source;
DROP VIEW IF EXISTS seeyon_extraction_project;
ALTER VIEW seeyon_memory_extraction_eligible RENAME TO seeyon_memory_extraction_source;
ALTER TABLE seeyon_agent_memory_extraction DROP COLUMN IF EXISTS dispatch_generation, DROP COLUMN IF EXISTS project_id;
