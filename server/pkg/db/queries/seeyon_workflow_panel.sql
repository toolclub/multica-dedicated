-- name: SeeyonFindWorkflowPanelChat :one
SELECT c.* FROM chat_session c
JOIN seeyon_workflow_panel_chat p ON p.workspace_id=c.workspace_id AND p.chat_session_id=c.id
WHERE p.workspace_id=sqlc.arg(workspace_id) AND p.document_id=sqlc.arg(document_id)
  AND p.issue_id=sqlc.arg(issue_id) AND c.creator_id=sqlc.arg(creator_id)
  AND c.agent_id=sqlc.arg(agent_id) AND c.status='active'
  AND c.project_id IS NOT DISTINCT FROM sqlc.narg(project_id)::uuid
ORDER BY c.created_at DESC, c.id DESC LIMIT 1;

-- name: SeeyonBindWorkflowPanelChat :exec
INSERT INTO seeyon_workflow_panel_chat (chat_session_id,workspace_id,document_id,issue_id)
VALUES ($1,$2,$3,$4);

-- name: SeeyonGetWorkflowPanelChat :one
SELECT * FROM seeyon_workflow_panel_chat WHERE workspace_id=$1 AND chat_session_id=$2;

-- name: SeeyonDeleteWorkflowPanelChat :exec
DELETE FROM seeyon_workflow_panel_chat WHERE workspace_id=$1 AND chat_session_id=$2;

-- name: SeeyonDeleteWorkspacePanelChats :exec
DELETE FROM seeyon_workflow_panel_chat WHERE workspace_id=$1;
