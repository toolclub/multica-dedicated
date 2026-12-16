DROP TRIGGER IF EXISTS seeyon_clear_chat_supplement_credentials ON chat_task_supplement;
DROP FUNCTION IF EXISTS seeyon_clear_chat_supplement_credentials();
ALTER TABLE chat_task_supplement DROP COLUMN IF EXISTS seeyon_credentials;
