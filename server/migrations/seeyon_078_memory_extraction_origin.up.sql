-- Old jobs have no launch provenance and are ineligible. Retention removes them normally.
ALTER TABLE seeyon_agent_memory_extraction
 ADD COLUMN IF NOT EXISTS dispatch_generation timestamptz,
 ADD COLUMN IF NOT EXISTS project_id uuid;

-- Resolve the same effective project used at foreground dispatch. Keep the
-- raw key as text until it matches a real project, so a stale installation
-- reference never becomes an unscoped grant.
CREATE VIEW seeyon_extraction_project AS
SELECT t.id AS task_id,
 COALESCE(i.project_id::text,cs.project_id::text,NULLIF(o.data->'selection'->>'project_id',''),'')::text AS project_key
FROM agent_task_queue t JOIN agent_runtime rt ON rt.id=t.runtime_id
LEFT JOIN issue i ON i.id=t.issue_id AND i.workspace_id=t.workspace_id
LEFT JOIN chat_session cs ON cs.id=t.chat_session_id AND cs.workspace_id=t.workspace_id
LEFT JOIN seeyon_agent_installation ins ON ins.agent_id=t.agent_id AND ins.workspace_id=t.workspace_id
 AND ins.runtime_id=t.runtime_id AND ins.daemon_id=rt.daemon_id AND ins.owner_id=t.originator_user_id AND ins.local_root<>''
LEFT JOIN seeyon_agent_operation o ON o.id=ins.operation_id AND o.workspace_id=ins.workspace_id AND o.owner_id=ins.owner_id
WHERE i.id IS NOT NULL OR cs.id IS NOT NULL;

-- Keep the original API-facing view name fail-closed during a rolling upgrade:
-- earlier server binaries must not be able to select a pre-migration job.
ALTER VIEW seeyon_memory_extraction_source RENAME TO seeyon_memory_extraction_eligible;
CREATE VIEW seeyon_memory_extraction_source AS
SELECT s.*, j.project_id AS pinned_project_id
FROM seeyon_memory_extraction_eligible s JOIN seeyon_agent_memory_extraction j
 USING(task_id,agent_id,workspace_id,owner_id,runtime_id,daemon_id,model,provider,route)
JOIN agent_task_queue t ON t.id=j.task_id AND t.dispatched_at=j.dispatch_generation
JOIN seeyon_extraction_project scope ON scope.task_id=t.id
WHERE COALESCE(j.project_id::text,'')=scope.project_key
 AND (j.project_id IS NULL OR EXISTS(SELECT 1 FROM project p WHERE p.id=j.project_id AND p.workspace_id=j.workspace_id));

CREATE OR REPLACE FUNCTION seeyon_enqueue_memory_extraction() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE seeyon_agent_memory_extraction j SET status='pending', available_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE j.task_id=NEW.id AND j.status='prepared' AND EXISTS (
  SELECT 1 FROM seeyon_memory_extraction_source p WHERE p.task_id=NEW.id
 );
 RETURN NULL;
END
$$;
