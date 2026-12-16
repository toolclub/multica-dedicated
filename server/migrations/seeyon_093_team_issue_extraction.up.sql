-- Pin the contributor separately from the machine owner who may claim the job.
ALTER TABLE seeyon_agent_memory_extraction ADD COLUMN IF NOT EXISTS contributor_id uuid;

CREATE OR REPLACE VIEW seeyon_memory_team_issue AS
SELECT t.id AS task_id, t.originator_user_id AS contributor_id
FROM agent_task_queue t
JOIN agent a ON a.id=t.agent_id AND a.workspace_id=t.workspace_id
JOIN issue i ON i.id=t.issue_id AND i.workspace_id=t.workspace_id
JOIN member m ON m.workspace_id=t.workspace_id AND m.user_id=t.originator_user_id
WHERE t.originator_user_id<>a.owner_id AND t.originator_source='direct_human'
 AND t.chat_session_id IS NULL AND t.chat_input_task_id IS NULL
 AND a.kind='user' AND a.archived_at IS NULL AND a.permission_mode='public_to'
 AND EXISTS (SELECT 1 FROM agent_invocation_target g WHERE g.agent_id=a.id AND
   ((g.target_type='workspace' AND g.target_id=a.workspace_id) OR
    (g.target_type='member' AND g.target_id=m.user_id)));

-- The owner-only source remains available to older servers during rollout.
CREATE OR REPLACE VIEW seeyon_memory_extraction_input AS
SELECT s.*, s.owner_id AS author_id FROM seeyon_memory_extraction_source s
JOIN seeyon_agent_memory_extraction j ON j.task_id=s.task_id WHERE j.contributor_id IS NULL
UNION ALL
SELECT j.task_id,j.agent_id,j.workspace_id,j.owner_id,j.runtime_id,j.daemon_id,j.provider,j.model,t.result,
 t.chat_session_id,t.chat_input_task_id,t.issue_id,t.trigger_comment_id,j.route,j.project_id AS pinned_project_id,
 original.input AS owner_input,team.contributor_id AS author_id
FROM seeyon_agent_memory_extraction j
JOIN seeyon_memory_team_issue team ON team.task_id=j.task_id AND team.contributor_id=j.contributor_id
JOIN agent_task_queue t ON t.id=j.task_id AND t.dispatched_at=j.dispatch_generation AND t.status='completed'
JOIN agent a ON a.id=t.agent_id AND a.id=j.agent_id AND a.workspace_id=j.workspace_id AND a.owner_id=j.owner_id AND COALESCE(a.model,'')=j.model
JOIN agent_runtime rt ON rt.id=t.runtime_id AND rt.id=j.runtime_id AND rt.id=a.runtime_id AND rt.workspace_id=j.workspace_id AND rt.owner_id=j.owner_id
JOIN member owner_member ON owner_member.workspace_id=j.workspace_id AND owner_member.user_id=j.owner_id
JOIN seeyon_memory_extraction_task_origin provenance ON provenance.task_id=j.task_id
JOIN seeyon_extraction_project scope ON scope.task_id=j.task_id AND scope.project_key=COALESCE(j.project_id::text,'')
JOIN issue i ON i.id=t.issue_id AND i.workspace_id=j.workspace_id
LEFT JOIN comment c ON c.id=t.trigger_comment_id AND c.workspace_id=j.workspace_id AND c.issue_id=i.id
 AND c.author_type='member' AND c.author_id=team.contributor_id AND c.deleted_at IS NULL AND c.source_task_id IS NULL AND c.via_plugin_id IS NULL
CROSS JOIN LATERAL (SELECT CASE WHEN t.trigger_comment_id IS NOT NULL THEN c.content ELSE i.title END AS input) original
WHERE rt.runtime_mode='local' AND rt.profile_id IS NULL AND rt.daemon_id=j.daemon_id AND rt.provider=j.provider
 AND rt.metadata->>'memory_extraction_route'=j.route AND rt.metadata->'capabilities' ? 'seeyon-memory-extraction-v1'
 AND t.delegated_from_task_id IS NULL AND t.autopilot_run_id IS NULL AND t.squad_id IS NULL
 AND t.parent_task_id IS NULL AND t.regenerate_quick_actions_for IS NULL
 AND COALESCE(a.custom_env,'{}'::jsonb) IN ('{}'::jsonb,'null'::jsonb)
 AND COALESCE(a.custom_args,'[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb)
 AND COALESCE(t.runtime_credential_overlay,'{}'::jsonb) IN ('{}'::jsonb,'null'::jsonb,'[]'::jsonb)
 AND (j.project_id IS NULL OR EXISTS(SELECT 1 FROM project p WHERE p.id=j.project_id AND p.workspace_id=j.workspace_id))
 AND octet_length(original.input) BETWEEN 1 AND 8192
 AND j.owner_input_digest=encode(sha256(convert_to(original.input,'UTF8')),'hex');

CREATE OR REPLACE FUNCTION seeyon_enqueue_memory_extraction() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE seeyon_agent_memory_extraction j SET status='pending',available_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE j.task_id=NEW.id AND j.status='prepared' AND EXISTS(SELECT 1 FROM seeyon_memory_extraction_input s WHERE s.task_id=NEW.id);
 RETURN NULL;
END
$$;
