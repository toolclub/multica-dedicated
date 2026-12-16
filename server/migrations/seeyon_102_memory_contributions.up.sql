-- A member can contribute only from their own direct chat with a locally
-- published agent. A shared runtime or workspace membership alone is insufficient.
CREATE VIEW seeyon_memory_member_chat AS
SELECT t.id AS task_id
FROM agent_task_queue t
JOIN agent a ON a.id=t.agent_id AND a.workspace_id=t.workspace_id
JOIN member m ON m.workspace_id=t.workspace_id AND m.user_id=t.originator_user_id
JOIN chat_session cs ON cs.id=t.chat_session_id AND cs.agent_id=a.id AND cs.workspace_id=a.workspace_id
  AND cs.creator_id=m.user_id AND NOT cs.is_agent_intro
JOIN agent_task_queue batch ON batch.id=t.chat_input_task_id AND batch.chat_session_id=cs.id
  AND batch.agent_id=a.id AND batch.workspace_id=a.workspace_id AND batch.originator_user_id=m.user_id
  AND batch.originator_source='direct_human'
JOIN seeyon_memory_extraction_task_origin origin ON origin.task_id=t.id
WHERE t.issue_id IS NULL AND t.originator_source='direct_human' AND m.user_id<>a.owner_id
 AND a.permission_mode='public_to' AND EXISTS (
  SELECT 1 FROM agent_invocation_target g WHERE g.agent_id=a.id AND
  ((g.target_type='workspace' AND g.target_id=a.workspace_id) OR (g.target_type='member' AND g.target_id=m.user_id)))
 AND NOT EXISTS(SELECT 1 FROM channel_chat_session_binding cb WHERE cb.chat_session_id=cs.id)
 AND NOT EXISTS(SELECT 1 FROM chat_message cm WHERE cm.task_id=batch.id AND cm.channel_ingested)
 AND NOT EXISTS(SELECT 1 FROM seeyon_agent_conversation c WHERE c.session_id=cs.id);

-- Pin at launch, but only consume the exact round and dispatch the node accepted.
CREATE VIEW seeyon_memory_node_run AS
SELECT t.id AS task_id, (n.state='accepted' AND n.accepted_run_id=t.id AND n.run_id=t.id
 AND n.reason<>'workflow_manually_completed') AS accepted
FROM agent_task_queue t
JOIN seeyon_workflow_run r ON r.task_id=t.id AND r.workspace_id=t.workspace_id AND NOT r.supplemental
JOIN seeyon_workflow_node n ON n.workspace_id=r.workspace_id AND n.document_id=r.document_id
 AND n.node_id=r.node_id AND n.round=r.round AND n.dispatch_epoch=r.dispatch_epoch AND n.issue_id=t.issue_id
WHERE t.chat_session_id IS NULL AND t.trigger_comment_id IS NULL AND t.rule_version_id IS NULL
 AND t.context->>'wakeup_id' IS NULL AND t.trigger_evidence_kind='issue_assignment'
 AND t.trigger_evidence_ref_id=t.issue_id;

ALTER VIEW seeyon_memory_extraction_input RENAME TO seeyon_memory_direct_input;
CREATE VIEW seeyon_memory_extraction_input AS
SELECT * FROM seeyon_memory_direct_input
UNION ALL
SELECT j.task_id,j.agent_id,j.workspace_id,j.owner_id,j.runtime_id,j.daemon_id,j.provider,j.model,t.result,
 t.chat_session_id,t.chat_input_task_id,t.issue_id,t.trigger_comment_id,j.route,j.project_id AS pinned_project_id,
 original.input AS owner_input,t.originator_user_id AS author_id
FROM seeyon_agent_memory_extraction j
JOIN agent_task_queue t ON t.id=j.task_id AND t.dispatched_at=j.dispatch_generation AND t.status='completed'
 AND t.originator_user_id=coalesce(j.contributor_id,j.owner_id) AND t.originator_source='direct_human'
JOIN agent a ON a.id=t.agent_id AND a.id=j.agent_id AND a.workspace_id=j.workspace_id AND a.owner_id=j.owner_id
 AND t.workspace_id=a.workspace_id AND coalesce(a.model,'')=j.model AND a.kind='user' AND a.archived_at IS NULL
JOIN agent_runtime rt ON rt.id=t.runtime_id AND rt.id=j.runtime_id AND rt.id=a.runtime_id AND rt.workspace_id=j.workspace_id AND rt.owner_id=j.owner_id
JOIN member m ON m.workspace_id=j.workspace_id AND m.user_id=j.owner_id
JOIN seeyon_extraction_project scope ON scope.task_id=j.task_id AND scope.project_key=coalesce(j.project_id::text,'')
LEFT JOIN issue i ON i.id=t.issue_id AND i.workspace_id=j.workspace_id
CROSS JOIN LATERAL (SELECT CASE WHEN t.chat_session_id IS NOT NULL THEN
 (SELECT string_agg(cm.content,E'\n\n' ORDER BY cm.created_at,cm.id) FROM chat_message cm
  WHERE cm.task_id=t.chat_input_task_id AND cm.chat_session_id=t.chat_session_id AND cm.role='user'
   AND btrim(cm.content,E' \t\r\n')<>'') ELSE i.title END AS input) original
WHERE ((j.contributor_id IS NOT NULL AND EXISTS(SELECT 1 FROM seeyon_memory_member_chat c WHERE c.task_id=t.id))
 OR (i.id IS NOT NULL AND j.project_id IS NOT NULL AND EXISTS(SELECT 1 FROM seeyon_memory_node_run r WHERE r.task_id=t.id AND r.accepted)
 AND (j.contributor_id IS NULL OR EXISTS(SELECT 1 FROM seeyon_memory_team_issue u WHERE u.task_id=t.id))))
 AND rt.runtime_mode='local' AND rt.profile_id IS NULL AND rt.daemon_id=j.daemon_id AND rt.provider=j.provider
 AND rt.metadata->>'memory_extraction_route'=j.route AND rt.metadata->'capabilities' ? 'seeyon-memory-extraction-v1'
 AND t.delegated_from_task_id IS NULL AND t.autopilot_run_id IS NULL AND t.squad_id IS NULL
 AND t.parent_task_id IS NULL AND t.regenerate_quick_actions_for IS NULL
 AND coalesce(a.custom_env,'{}'::jsonb) IN ('{}'::jsonb,'null'::jsonb)
 AND coalesce(a.custom_args,'[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb)
 AND coalesce(t.runtime_credential_overlay,'{}'::jsonb) IN ('{}'::jsonb,'null'::jsonb,'[]'::jsonb)
 AND (j.project_id IS NULL OR EXISTS(SELECT 1 FROM project p WHERE p.id=j.project_id AND p.workspace_id=j.workspace_id))
 AND octet_length(original.input) BETWEEN 1 AND 8192
 AND j.owner_input_digest=encode(sha256(convert_to(original.input,'UTF8')),'hex');

CREATE FUNCTION seeyon_enqueue_accepted_memory() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE seeyon_agent_memory_extraction SET status='pending',available_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE task_id=NEW.accepted_run_id AND status='prepared'
 AND EXISTS(SELECT 1 FROM seeyon_memory_extraction_input s WHERE s.task_id=NEW.accepted_run_id);
 RETURN NULL;
END
$$;
CREATE TRIGGER seeyon_memory_node_accepted AFTER INSERT OR UPDATE OF state,accepted_run_id ON seeyon_workflow_node
FOR EACH ROW WHEN (NEW.state='accepted' AND NEW.accepted_run_id IS NOT NULL)
EXECUTE FUNCTION seeyon_enqueue_accepted_memory();
