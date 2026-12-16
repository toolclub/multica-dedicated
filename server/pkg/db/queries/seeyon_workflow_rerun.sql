-- name: SeeyonCancelPendingWorkflowRerunTasks :many
UPDATE agent_task_queue t
SET status='cancelled',completed_at=now(),prepare_lease_expires_at=NULL,
 cancelled_by_type='system',cancelled_by_id=NULL,cancelled_by_name=NULL
WHERE t.issue_id=sqlc.arg(issue_id) AND t.agent_id=sqlc.arg(agent_id)
 AND t.status IN ('queued','dispatched','deferred')
 AND t.comment_thread_id IS NOT DISTINCT FROM comment_thread_root_id(sqlc.narg(thread_comment_id)::uuid)
 AND EXISTS(
  SELECT 1 FROM seeyon_workflow_run source
  JOIN seeyon_workflow_node n ON n.workspace_id=source.workspace_id AND n.document_id=source.document_id AND n.node_id=source.node_id AND n.round=source.round AND n.dispatch_epoch=source.dispatch_epoch
  JOIN seeyon_workflow_run pending ON pending.task_id=t.id AND pending.workspace_id=source.workspace_id AND pending.document_id=source.document_id AND pending.node_id=source.node_id AND pending.round=source.round AND pending.dispatch_epoch=source.dispatch_epoch
  WHERE source.task_id=sqlc.arg(source_task_id) AND t.workspace_id=source.workspace_id
 ) RETURNING t.*;
