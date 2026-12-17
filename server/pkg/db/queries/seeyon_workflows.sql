-- name: SeeyonWorkflowEnabled :one
SELECT COALESCE((SELECT enabled FROM seeyon_workflow_config WHERE workspace_id=$1), false)::boolean;
-- name: SeeyonSetWorkflowEnabled :exec
INSERT INTO seeyon_workflow_config (workspace_id,enabled) VALUES ($1,$2) ON CONFLICT(workspace_id) DO UPDATE SET enabled=EXCLUDED.enabled;
-- name: SeeyonGetWorkflow :one
SELECT * FROM seeyon_workflow_document WHERE id=$1 AND workspace_id=$2;
-- name: SeeyonLockWorkflow :one
SELECT * FROM seeyon_workflow_document WHERE id=$1 AND workspace_id=$2 FOR UPDATE;
-- name: SeeyonLockWorkflowForIssue :many
SELECT * FROM seeyon_workflow_document WHERE workspace_id=$1 AND issue_id=$2 AND kind='reference' AND deleted_at IS NULL FOR UPDATE;
-- name: SeeyonListWorkflows :many
SELECT * FROM seeyon_workflow_document WHERE workspace_id=$1 AND kind=$2 AND (deleted_at IS NOT NULL) = sqlc.arg(deleted)::boolean ORDER BY updated_at DESC;
-- name: SeeyonCreateWorkflow :one
INSERT INTO seeyon_workflow_document(workspace_id,kind,owner_id,name,graph,chat_session_id,issue_id,source_template_id,project_id,project_locked,project_required,source_template_revision) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING *;
-- name: SeeyonUpdateWorkflow :one
UPDATE seeyon_workflow_document SET name=$3,graph=$4,version=version+1,active_revision=$5,published=$6,chat_session_id=$7,issue_id=$8,deleted_at=$9,project_id=$10,project_locked=$11,updated_at=now() WHERE id=$1 AND workspace_id=$2 RETURNING *;
-- name: SeeyonCreateWorkflowRevision :one
INSERT INTO seeyon_workflow_revision(document_id,revision,name,graph,text,summary,created_by) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING *;
-- name: SeeyonGetWorkflowRevision :one
SELECT * FROM seeyon_workflow_revision WHERE document_id=$1 AND revision=$2;
-- name: SeeyonListWorkflowRevisions :many
SELECT * FROM seeyon_workflow_revision WHERE document_id=$1 ORDER BY revision DESC;
-- name: SeeyonFindWorkflowContext :many
SELECT * FROM seeyon_workflow_document WHERE workspace_id=$1 AND kind='reference' AND deleted_at IS NULL AND ((chat_session_id=sqlc.narg(chat_session_id)) OR (issue_id=sqlc.narg(issue_id))) ORDER BY updated_at DESC;
-- name: SeeyonGetWorkflowTaskSnapshot :one
SELECT * FROM seeyon_workflow_task_snapshot WHERE task_id=$1;
-- name: SeeyonCreateWorkflowTaskSnapshot :one
INSERT INTO seeyon_workflow_task_snapshot(task_id,document_id,revision,text,workspace_id,proposal_revision,proposal_plan_hash,requirement_start) VALUES ($1,$2,$3,$4,$5,sqlc.narg(proposal_revision),sqlc.narg(proposal_plan_hash),sqlc.narg(requirement_start)) ON CONFLICT(task_id) DO UPDATE SET task_id=EXCLUDED.task_id RETURNING *;
-- name: SeeyonWorkflowAssigneeVisible :one
WITH allowed_agents AS (
 SELECT a.id FROM agent a
 WHERE a.archived_at IS NULL AND a.kind='user'
 AND (a.workspace_id=sqlc.arg(workspace_id) OR a.is_global OR EXISTS(SELECT 1 FROM agent_workspace_share s WHERE s.agent_id=a.id AND s.workspace_id=sqlc.arg(workspace_id)))
 AND CASE WHEN COALESCE(a.system_key,'')<>'' AND a.workspace_id<>sqlc.arg(workspace_id)
 THEN EXISTS(SELECT 1 FROM agent_workspace_share s WHERE s.agent_id=a.id AND s.workspace_id=sqlc.arg(workspace_id) AND s.created_by=sqlc.arg(user_id))
 ELSE a.owner_id=sqlc.arg(user_id) OR (a.permission_mode='public_to' AND EXISTS(
 SELECT 1 FROM agent_invocation_target t WHERE t.agent_id=a.id AND (
 (t.target_type='workspace' AND EXISTS(SELECT 1 FROM member m WHERE m.workspace_id=sqlc.arg(workspace_id) AND m.user_id=sqlc.arg(user_id)))
 OR (t.target_type='member' AND t.target_id=sqlc.arg(user_id))))) END
)
SELECT CASE sqlc.arg(kind)::text
 WHEN 'member' THEN EXISTS(SELECT 1 FROM member m WHERE m.workspace_id=sqlc.arg(workspace_id) AND m.user_id=sqlc.arg(assignee_id))
 WHEN 'agent' THEN EXISTS(SELECT 1 FROM allowed_agents a WHERE a.id=sqlc.arg(assignee_id))
 WHEN 'squad' THEN EXISTS(SELECT 1 FROM squad sq JOIN allowed_agents a ON a.id=sq.leader_id WHERE sq.id=sqlc.arg(assignee_id) AND sq.workspace_id=sqlc.arg(workspace_id) AND sq.archived_at IS NULL)
 ELSE false END::boolean;
-- name: SeeyonWorkflowSnapshotsByTasks :many
SELECT * FROM seeyon_workflow_task_snapshot WHERE task_id=ANY(sqlc.arg(task_ids)::uuid[]);
-- name: SeeyonDetachWorkflowChat :exec
WITH detached AS (
 UPDATE seeyon_workflow_document SET chat_session_id=NULL,deleted_at=CASE WHEN issue_id IS NULL THEN now() ELSE deleted_at END,version=version+1,updated_at=now() WHERE chat_session_id=$1 RETURNING id,workspace_id,deleted_at
)
UPDATE seeyon_workflow_execution e SET state='paused',version=e.version+1,updated_at=now() FROM detached d WHERE e.workspace_id=d.workspace_id AND e.document_id=d.id AND d.deleted_at IS NOT NULL AND e.state='active';
-- name: SeeyonDetachWorkflowIssue :exec
WITH detached AS (
 UPDATE seeyon_workflow_document SET issue_id=NULL,deleted_at=CASE WHEN chat_session_id IS NULL THEN now() ELSE deleted_at END,version=version+1,updated_at=now() WHERE issue_id=$1 RETURNING id,workspace_id
)
UPDATE seeyon_workflow_execution e SET state='paused',version=e.version+1,updated_at=now() FROM detached d WHERE e.workspace_id=d.workspace_id AND e.document_id=d.id AND e.state='active';
-- name: SeeyonDeleteWorkflowWorkspaceSnapshots :exec
DELETE FROM seeyon_workflow_task_snapshot s WHERE s.workspace_id=$1 OR s.document_id IN (SELECT d.id FROM seeyon_workflow_document d WHERE d.workspace_id=$1);
-- name: SeeyonDeleteWorkflowWorkspaceRevisions :exec
DELETE FROM seeyon_workflow_revision WHERE document_id IN (SELECT id FROM seeyon_workflow_document WHERE workspace_id=$1);
-- name: SeeyonDeleteWorkflowWorkspaceDocuments :exec
DELETE FROM seeyon_workflow_document WHERE workspace_id=$1;
-- name: SeeyonDeleteWorkflowWorkspaceConfig :exec
DELETE FROM seeyon_workflow_config WHERE workspace_id=$1;
-- name: SeeyonLockWorkflowChat :one
SELECT id FROM chat_session WHERE id=$1 AND workspace_id=$2 AND creator_id=$3 FOR KEY SHARE;
-- name: SeeyonLockWorkflowIssue :one
SELECT id FROM issue WHERE id=$1 AND workspace_id=$2 FOR KEY SHARE;
-- name: SeeyonListWorkflowReferences :many
SELECT * FROM seeyon_workflow_document d
WHERE d.workspace_id=sqlc.arg(workspace_id) AND d.kind='reference'
 AND (d.deleted_at IS NOT NULL)=sqlc.arg(deleted)::boolean
 AND (
  (sqlc.narg(chat_session_id)::uuid IS NOT NULL AND d.chat_session_id=sqlc.narg(chat_session_id))
  OR (sqlc.narg(issue_id)::uuid IS NOT NULL AND d.issue_id=sqlc.narg(issue_id))
  OR (sqlc.narg(chat_session_id)::uuid IS NULL AND sqlc.narg(issue_id)::uuid IS NULL AND d.owner_id=sqlc.arg(owner_id) AND d.chat_session_id IS NULL AND d.issue_id IS NULL)
 ) ORDER BY d.updated_at DESC;

-- name: SeeyonFindWorkflowIssueContext :many
WITH RECURSIVE ancestors AS (
 SELECT i.id,i.parent_issue_id,ARRAY[i.id] AS path,0 AS depth
 FROM issue i WHERE i.id=sqlc.arg(issue_id) AND i.workspace_id=sqlc.arg(workspace_id)
 UNION ALL
 SELECT i.id,i.parent_issue_id,a.path || i.id,a.depth+1
 FROM issue i JOIN ancestors a ON i.id=a.parent_issue_id
 WHERE i.workspace_id=sqlc.arg(workspace_id) AND NOT i.id=ANY(a.path)
)
SELECT d.* FROM seeyon_workflow_document d JOIN ancestors a ON d.issue_id=a.id
WHERE d.workspace_id=sqlc.arg(workspace_id) AND d.kind='reference' AND d.deleted_at IS NULL
ORDER BY a.depth,d.updated_at DESC LIMIT 1;

-- name: SeeyonGetWorkflowSnapshotDocument :one
SELECT d.* FROM seeyon_workflow_document d
JOIN seeyon_workflow_task_snapshot s ON s.document_id=d.id
WHERE s.task_id=$1 AND d.workspace_id=COALESCE(s.workspace_id,d.workspace_id);

-- name: SeeyonWorkflowIssueFacts :many
SELECT i.id,i.number,i.title,i.status,i.assignee_type,i.assignee_id,i.project_id,i.stage,
 t.id AS latest_run_id,COALESCE(t.status,'')::text AS latest_run_status,t.created_at AS latest_run_created_at,t.completed_at AS latest_run_completed_at,
 (SELECT count(*) FROM agent_task_queue a WHERE a.issue_id=i.id AND seeyon_workflow_run_unsettled(a.status,a.started_at,a.ldap_stop_ack_at,sqlc.arg(require_stop_receipt)::boolean))::integer AS active_run_count
FROM issue i LEFT JOIN LATERAL (
 SELECT id,status,created_at,completed_at FROM agent_task_queue WHERE issue_id=i.id ORDER BY created_at DESC,id DESC LIMIT 1
) t ON true
WHERE i.workspace_id=$1 AND i.id=ANY(sqlc.arg(issue_ids)::uuid[]);

-- name: SeeyonWorkflowHasUnsettledExecution :one
SELECT EXISTS(SELECT 1 FROM agent_task_queue WHERE issue_id=$1 AND
 seeyon_workflow_run_unsettled(status,started_at,ldap_stop_ack_at,sqlc.arg(require_stop_receipt)::boolean))::boolean;

-- name: SeeyonWorkflowProposalReady :one
SELECT EXISTS (
 SELECT 1 FROM chat_message m
 JOIN agent_task_queue t ON t.id=m.task_id
 JOIN seeyon_workflow_task_snapshot s ON s.task_id=t.id
 WHERE m.chat_session_id=sqlc.arg(chat_session_id) AND m.role='assistant' AND t.status='completed'
 AND position('```mermaid' in m.content)>0 AND (position('flowchart' in m.content)>0 OR position('graph ' in m.content)>0)
 AND COALESCE(s.proposal_document_id,s.document_id)=sqlc.arg(document_id)::uuid AND s.proposal_plan_hash=sqlc.arg(plan_hash)
 AND NOT EXISTS(SELECT 1 FROM chat_message newer WHERE newer.chat_session_id=m.chat_session_id AND newer.created_at>m.created_at)
 AND NOT EXISTS(SELECT 1 FROM agent_task_queue active WHERE active.chat_session_id=m.chat_session_id AND active.status NOT IN ('completed','failed','cancelled'))
)::boolean;

-- name: SeeyonCaptureWorkflowFacts :one
UPDATE seeyon_workflow_task_snapshot SET facts_text=COALESCE(facts_text,sqlc.arg(facts_text)::text)
WHERE task_id=$1 RETURNING *;

-- name: SeeyonWorkflowMikaCreator :one
-- Ordinary Mika drafts belong to the delegated user. A template panel
-- delegates the member's edit of this one document, not its ownership.
SELECT t.chat_session_id, t.issue_id, m.user_id, p.document_id AS panel_template_id
FROM agent_task_queue t
JOIN agent a ON a.id=t.agent_id AND a.system_key='mika' AND a.archived_at IS NULL
 AND (a.workspace_id=t.workspace_id OR EXISTS (
   SELECT 1 FROM agent_workspace_share share WHERE share.agent_id=a.id AND share.workspace_id=t.workspace_id
     AND share.status='active' AND share.created_by=COALESCE(t.originator_user_id,t.initiator_user_id)
 ))
JOIN member m ON m.workspace_id=t.workspace_id AND m.user_id=COALESCE(t.originator_user_id,t.initiator_user_id)
LEFT JOIN seeyon_workflow_panel_chat p ON p.workspace_id=t.workspace_id
  AND p.chat_session_id=t.chat_session_id AND p.issue_id IS NULL
WHERE t.id=sqlc.arg(task_id) AND t.agent_id=sqlc.arg(agent_id) AND t.workspace_id=sqlc.arg(workspace_id)
AND (p.document_id IS NULL OR EXISTS (
  SELECT 1 FROM chat_session c WHERE c.workspace_id=t.workspace_id AND c.id=t.chat_session_id
    AND c.creator_id=m.user_id AND c.agent_id=t.agent_id
))
AND t.status IN ('running','dispatched') AND (t.chat_session_id IS NOT NULL OR t.issue_id IS NOT NULL)
FOR SHARE OF t;

-- name: SeeyonFindOwnedWorkflowTemplate :one
SELECT * FROM seeyon_workflow_document
WHERE workspace_id=$1 AND owner_id=$2 AND name=$3 AND kind='template' AND deleted_at IS NULL
ORDER BY created_at DESC, id LIMIT 1;

-- name: SeeyonPublishedTemplateChoices :many
SELECT d.id, r.name, r.revision AS active_revision
FROM seeyon_workflow_document d
JOIN seeyon_workflow_revision r ON r.document_id=d.id AND r.revision=d.active_revision
WHERE d.workspace_id=$1 AND d.kind='template' AND d.published AND d.deleted_at IS NULL
ORDER BY r.name, d.id;
