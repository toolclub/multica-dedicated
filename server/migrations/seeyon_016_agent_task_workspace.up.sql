-- Seeyon-only. The workspace a run belongs to, recorded on the task itself.
--
-- A shared or global agent runs inside the receiving workspace while its agent
-- row stays with the publisher, so no task row could answer "which workspace
-- did this run serve". Every surface guessed differently and the guesses
-- disagreed: quick-create issue creation joined agent (404 for shared agents),
-- agent history re-derived the context through issue/chat/autopilot
-- (quick-create runs invisible), and the workspace snapshot filtered by the
-- agent's home (shared runs invisible). This column is the one source of truth.
--
-- Backfill follows the run's own context. The agent fallback is the same
-- approximation the old reads used and only covers rows whose context is gone.
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS workspace_id UUID;

UPDATE agent_task_queue t
SET workspace_id = i.workspace_id
FROM issue i
WHERE t.issue_id = i.id
  AND t.workspace_id IS NULL;

UPDATE agent_task_queue t
SET workspace_id = cs.workspace_id
FROM chat_session cs
WHERE t.chat_session_id = cs.id
  AND t.workspace_id IS NULL;

UPDATE agent_task_queue t
SET workspace_id = ap.workspace_id
FROM autopilot_run ar
JOIN autopilot ap ON ap.id = ar.autopilot_id
WHERE t.autopilot_run_id = ar.id
  AND t.workspace_id IS NULL;

-- quick_create carries its workspace in the typed context and has no source FK
-- (the issue it eventually creates does not exist yet).
UPDATE agent_task_queue
SET workspace_id = (context->>'workspace_id')::uuid
WHERE workspace_id IS NULL
  AND context->>'type' = 'quick_create'
  AND context->>'workspace_id' ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$';

UPDATE agent_task_queue t
SET workspace_id = a.workspace_id
FROM agent a
WHERE t.agent_id = a.id
  AND t.workspace_id IS NULL;

-- Every writer must land a workspace. The eight production INSERTs set it
-- explicitly from the run's own source; this trigger is the derivation of last
-- resort for writers that cannot (fixtures, and any future path that forgets):
-- it uses the same precedence as the backfill, falls back to the agent's home,
-- and leaves NULL when nothing can be derived so the NOT NULL below rejects the
-- row instead of silently filing it under the wrong workspace.
CREATE OR REPLACE FUNCTION set_agent_task_workspace() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.workspace_id IS NOT NULL THEN
    RETURN NEW;
  END IF;
  IF NEW.issue_id IS NOT NULL THEN
    SELECT i.workspace_id INTO NEW.workspace_id FROM issue i WHERE i.id = NEW.issue_id;
  END IF;
  IF NEW.workspace_id IS NULL AND NEW.chat_session_id IS NOT NULL THEN
    SELECT cs.workspace_id INTO NEW.workspace_id FROM chat_session cs WHERE cs.id = NEW.chat_session_id;
  END IF;
  IF NEW.workspace_id IS NULL AND NEW.autopilot_run_id IS NOT NULL THEN
    SELECT ap.workspace_id INTO NEW.workspace_id
    FROM autopilot_run ar
    JOIN autopilot ap ON ap.id = ar.autopilot_id
    WHERE ar.id = NEW.autopilot_run_id;
  END IF;
  IF NEW.workspace_id IS NULL
     AND NEW.context->>'type' = 'quick_create'
     AND NEW.context->>'workspace_id' ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN
    NEW.workspace_id := (NEW.context->>'workspace_id')::uuid;
  END IF;
  IF NEW.workspace_id IS NULL THEN
    SELECT a.workspace_id INTO NEW.workspace_id FROM agent a WHERE a.id = NEW.agent_id;
  END IF;
  RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS set_agent_task_workspace ON agent_task_queue;
CREATE TRIGGER set_agent_task_workspace
BEFORE INSERT ON agent_task_queue
FOR EACH ROW EXECUTE FUNCTION set_agent_task_workspace();

ALTER TABLE agent_task_queue ALTER COLUMN workspace_id SET NOT NULL;
