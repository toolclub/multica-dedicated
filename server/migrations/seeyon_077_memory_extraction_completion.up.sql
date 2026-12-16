-- Activation starts with the next successful completion. Enqueue atomically so
-- a stopped server/daemon can drain its backlog without scanning old chats.
CREATE OR REPLACE FUNCTION seeyon_enqueue_memory_extraction() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO seeyon_agent_memory_extraction(task_id,agent_id,workspace_id,owner_id,runtime_id,daemon_id,model,provider,route)
 SELECT task_id,agent_id,workspace_id,owner_id,runtime_id,daemon_id,model,provider,route FROM seeyon_memory_extraction_source WHERE task_id=NEW.id
 ON CONFLICT(task_id) DO NOTHING;
 RETURN NULL;
END
$$;
CREATE OR REPLACE TRIGGER seeyon_memory_extraction_completed AFTER UPDATE OF status ON agent_task_queue
FOR EACH ROW WHEN (NEW.status='completed' AND OLD.status IS DISTINCT FROM NEW.status AND coalesce(OLD.runtime_credential_overlay,'{}'::jsonb) IN ('{}'::jsonb,'null'::jsonb,'[]'::jsonb))
EXECUTE FUNCTION seeyon_enqueue_memory_extraction();
