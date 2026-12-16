-- A pending message may need a new task after the original task's terminal
-- trigger has cleared its credentials. Keep only the sender's sealed snapshot.
ALTER TABLE chat_task_supplement ADD COLUMN IF NOT EXISTS seeyon_credentials jsonb;

CREATE OR REPLACE FUNCTION seeyon_clear_chat_supplement_credentials()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.seeyon_credentials := NULL;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS seeyon_clear_chat_supplement_credentials ON chat_task_supplement;
CREATE TRIGGER seeyon_clear_chat_supplement_credentials
    BEFORE UPDATE OF status ON chat_task_supplement
    FOR EACH ROW WHEN (NEW.status IN ('delivered', 'requeued', 'withdrawn') AND NEW.seeyon_credentials IS NOT NULL)
    EXECUTE FUNCTION seeyon_clear_chat_supplement_credentials();
