-- Ordinary issue assignments and comments snapshot the current board status in workflow_step.
CREATE OR REPLACE VIEW seeyon_memory_extraction_task_origin AS
SELECT t.id AS task_id FROM agent_task_queue t
WHERE t.rule_version_id IS NULL AND t.context->>'wakeup_id' IS NULL
 AND NOT EXISTS(SELECT 1 FROM seeyon_workflow_task_snapshot x WHERE x.task_id=t.id AND (x.document_id IS NOT NULL OR x.text<>''))
 AND NOT EXISTS(SELECT 1 FROM seeyon_workflow_run run WHERE run.task_id=t.id)
 AND (t.workflow_step IS NULL OR (
   t.issue_id IS NOT NULL AND t.chat_session_id IS NULL AND t.handoff_note IS NULL
   AND ((t.trigger_comment_id IS NULL AND t.trigger_evidence_kind='issue_assignment' AND t.trigger_evidence_ref_id=t.issue_id)
     OR (t.trigger_evidence_kind='comment' AND t.trigger_evidence_ref_id=t.trigger_comment_id))
 ));

CREATE OR REPLACE VIEW seeyon_memory_extraction_eligible AS
SELECT t.id AS task_id, a.id AS agent_id, a.workspace_id, a.owner_id, rt.id AS runtime_id, rt.daemon_id,
 rt.provider, coalesce(a.model,'') AS model, t.result, t.chat_session_id, t.chat_input_task_id, t.issue_id, t.trigger_comment_id, rt.metadata->>'memory_extraction_route' AS route
FROM agent_task_queue t
JOIN agent a ON a.id=t.agent_id AND a.workspace_id=t.workspace_id AND a.owner_id=t.originator_user_id
JOIN agent_runtime rt ON rt.id=t.runtime_id AND rt.id=a.runtime_id AND rt.owner_id=a.owner_id AND rt.workspace_id=a.workspace_id
JOIN member m ON m.workspace_id=a.workspace_id AND m.user_id=a.owner_id
WHERE t.status='completed' AND t.originator_source='direct_human' AND t.delegated_from_task_id IS NULL AND a.kind='user' AND a.archived_at IS NULL
 AND coalesce(a.custom_env,'{}'::jsonb) IN ('null'::jsonb,'{}'::jsonb) AND coalesce(a.custom_args,'[]'::jsonb) IN ('null'::jsonb,'[]'::jsonb)
 AND (rt.metadata->>'memory_extraction_route') ~ '^[0-9a-f]{64}$' AND rt.runtime_mode='local' AND coalesce(rt.daemon_id,'')<>'' AND (rt.metadata->'capabilities') ? 'seeyon-memory-extraction-v1'
 AND t.autopilot_run_id IS NULL AND t.parent_task_id IS NULL
 AND t.squad_id IS NULL AND t.regenerate_quick_actions_for IS NULL
 AND EXISTS(SELECT 1 FROM seeyon_memory_extraction_task_origin src WHERE src.task_id=t.id)
 AND ( (t.issue_id IS NULL AND t.chat_input_task_id IS NOT NULL AND EXISTS (
 SELECT 1 FROM chat_session cs WHERE cs.id=t.chat_session_id AND cs.agent_id=a.id AND cs.workspace_id=a.workspace_id AND cs.creator_id=a.owner_id AND NOT cs.is_agent_intro)
 AND EXISTS(SELECT 1 FROM agent_task_queue batch WHERE batch.id=t.chat_input_task_id AND batch.chat_session_id=t.chat_session_id AND batch.agent_id=t.agent_id AND batch.workspace_id=t.workspace_id AND batch.originator_user_id=a.owner_id AND batch.originator_source='direct_human')
 AND NOT EXISTS(SELECT 1 FROM channel_chat_session_binding cb WHERE cb.chat_session_id=t.chat_session_id)
 AND NOT EXISTS(SELECT 1 FROM chat_message cm WHERE cm.task_id=t.chat_input_task_id AND cm.channel_ingested)
 AND NOT EXISTS(SELECT 1 FROM seeyon_agent_conversation c WHERE c.session_id=t.chat_session_id))
 OR (t.chat_session_id IS NULL AND EXISTS(SELECT 1 FROM issue i WHERE i.id=t.issue_id AND i.workspace_id=a.workspace_id)) );
