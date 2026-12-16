-- name: SeeyonWorkflowProposalStillLatest :one
SELECT EXISTS (
 SELECT 1 FROM chat_message m
 JOIN agent_task_queue t ON t.id=m.task_id
 JOIN seeyon_workflow_task_snapshot s ON s.task_id=t.id
 WHERE m.id=sqlc.arg(message_id) AND m.chat_session_id=sqlc.arg(chat_session_id)
 AND m.role='assistant' AND t.status='completed' AND COALESCE(s.proposal_document_id,s.document_id)=sqlc.arg(document_id)::uuid
 AND s.proposal_plan_hash=sqlc.arg(plan_hash)
 AND NOT EXISTS (SELECT 1 FROM chat_message newer WHERE newer.chat_session_id=m.chat_session_id AND newer.created_at>m.created_at)
 AND NOT EXISTS (SELECT 1 FROM agent_task_queue active WHERE active.chat_session_id=m.chat_session_id
   AND active.id<>sqlc.arg(current_task_id) AND active.status NOT IN ('completed','failed','cancelled'))
)::boolean;

-- name: SeeyonRecordWorkflowProposal :execrows
-- Proposal output is separate from the immutable input revision/text. Only the
-- original live chat task may update the plan it will present on completion.
WITH live AS (
 SELECT id FROM agent_task_queue
 WHERE workspace_id=sqlc.arg(workspace_id) AND id=sqlc.arg(task_id)
   AND chat_session_id=sqlc.arg(chat_session_id)
   AND status IN ('dispatched','running','waiting_local_directory')
 FOR SHARE
)
UPDATE seeyon_workflow_task_snapshot s
SET proposal_revision=sqlc.arg(revision), proposal_plan_hash=sqlc.arg(plan_hash)
WHERE s.workspace_id=sqlc.arg(workspace_id) AND s.task_id IN (SELECT id FROM live)
  AND s.document_id=sqlc.arg(document_id);

-- name: SeeyonRecordNewMikaWorkflowProposal :execrows
-- A new chat canvas may first exist during the run. Preserve its empty input
-- snapshot, and bind the output proposal to the exact document for confirmation.
WITH live AS (
 SELECT t.id,t.workspace_id FROM agent_task_queue t
 JOIN agent a ON a.id=t.agent_id AND a.system_key='mika' AND a.archived_at IS NULL
 AND (a.workspace_id=t.workspace_id OR EXISTS (
   SELECT 1 FROM agent_workspace_share share WHERE share.agent_id=a.id AND share.workspace_id=t.workspace_id
     AND share.status='active' AND share.created_by=COALESCE(t.originator_user_id,t.initiator_user_id)
 ))
 WHERE t.workspace_id=sqlc.arg(workspace_id) AND t.id=sqlc.arg(task_id)
   AND t.chat_session_id=sqlc.arg(chat_session_id) AND t.status IN ('dispatched','running')
 FOR SHARE OF t
)
INSERT INTO seeyon_workflow_task_snapshot AS s
(task_id,workspace_id,revision,text,proposal_document_id,proposal_revision,proposal_plan_hash)
SELECT id, workspace_id, 0, '', sqlc.arg(document_id)::uuid, sqlc.arg(revision)::integer, sqlc.arg(plan_hash)::text FROM live
ON CONFLICT(task_id) DO UPDATE SET proposal_document_id=EXCLUDED.proposal_document_id,
 proposal_revision=EXCLUDED.proposal_revision,proposal_plan_hash=EXCLUDED.proposal_plan_hash
WHERE s.workspace_id=EXCLUDED.workspace_id AND s.document_id IS NULL
 AND (s.proposal_document_id IS NULL OR s.proposal_document_id=EXCLUDED.proposal_document_id);

-- name: SeeyonCaptureConversationEvidence :exec
UPDATE seeyon_workflow_task_snapshot
SET conversation_user_id=sqlc.arg(user_id), conversation_proposal_message_id=sqlc.arg(proposal_message_id),
 conversation_plan_hash=sqlc.arg(plan_hash), conversation_credential_consent=sqlc.arg(consent)
WHERE task_id=sqlc.arg(task_id) AND document_id=sqlc.arg(document_id) AND workspace_id=sqlc.arg(workspace_id);

-- name: SeeyonConversationEvidence :one
SELECT s.*, m.id AS message_id, m.content AS message_content
FROM seeyon_workflow_task_snapshot s
JOIN agent_task_queue t ON t.id=s.task_id AND t.workspace_id=s.workspace_id
JOIN chat_session c ON c.id=t.chat_session_id AND c.workspace_id=s.workspace_id AND c.agent_id=t.agent_id
JOIN seeyon_workflow_document d ON d.id=s.document_id AND d.workspace_id=s.workspace_id AND d.chat_session_id=c.id
JOIN chat_message m ON m.task_id=t.id AND m.chat_session_id=c.id AND m.role='user' AND m.message_kind='message' AND NOT m.channel_ingested
JOIN chat_message p ON p.id=s.conversation_proposal_message_id AND p.chat_session_id=c.id AND p.role='assistant'
JOIN agent_task_queue pt ON pt.id=p.task_id AND pt.status='completed'
JOIN seeyon_workflow_task_snapshot ps ON ps.task_id=pt.id AND COALESCE(ps.proposal_document_id,ps.document_id)=d.id AND ps.proposal_plan_hash=s.conversation_plan_hash
WHERE s.workspace_id=sqlc.arg(workspace_id) AND s.document_id=sqlc.arg(document_id) AND s.task_id=sqlc.arg(task_id)
 AND s.conversation_user_id=d.owner_id AND s.conversation_user_id=t.originator_user_id
 AND t.status IN ('dispatched','running','waiting_local_directory') AND d.deleted_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM chat_message newer WHERE newer.chat_session_id=c.id AND newer.role='user' AND (newer.created_at,newer.id)>(m.created_at,m.id))
ORDER BY m.created_at DESC,m.id DESC LIMIT 1 FOR SHARE OF t;

-- name: SeeyonConsumeConversationEvidence :exec
UPDATE seeyon_workflow_task_snapshot SET conversation_consumed_at=COALESCE(conversation_consumed_at,now())
WHERE task_id=sqlc.arg(task_id) AND workspace_id=sqlc.arg(workspace_id) AND document_id=sqlc.arg(document_id);

-- name: SeeyonLockConversationChat :one
SELECT id FROM chat_session WHERE id=sqlc.arg(chat_session_id) AND workspace_id=sqlc.arg(workspace_id) FOR UPDATE;
