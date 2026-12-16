-- name: SeeyonWorkflowWaitingRuns :many
WITH RECURSIVE scope AS (
 SELECT n.node_id,i.id FROM seeyon_workflow_node n JOIN issue i ON i.id=n.issue_id AND i.workspace_id=n.workspace_id WHERE n.workspace_id=$1 AND n.document_id=$2 AND n.state <> 'released' AND NOT (n.state='retired' AND n.reason='workflow_manually_released') AND n.node_id=ANY(sqlc.arg(node_ids)::text[])
 UNION
 SELECT s.node_id,i.id FROM scope s JOIN issue i ON i.parent_issue_id=s.id WHERE i.workspace_id=$1
)
SELECT DISTINCT s.node_id,t.id AS task_id,t.issue_id,
 (w.issue_prefix || '-' || i.number::text)::text AS issue_identifier,
 COALESCE(a.name,'')::text AS agent_name,t.runtime_id,
 COALESCE(NULLIF(rt.custom_name,''),NULLIF(rt.provider,''),'Runtime')::text AS runtime_label,
 COALESCE(t.completed_at,sqlc.arg(requested_at)::timestamptz)::timestamptz AS waiting_since,
 t.dispatched_at,(t.status='cancelled' AND t.dispatched_at IS NOT NULL AND t.ldap_stop_ack_at IS NULL)::boolean AS can_confirm_stopped
FROM scope s JOIN agent_task_queue t ON t.issue_id=s.id AND t.workspace_id=$1
JOIN issue i ON i.id=t.issue_id AND i.workspace_id=$1 JOIN workspace w ON w.id=$1
LEFT JOIN agent a ON a.id=t.agent_id LEFT JOIN agent_runtime rt ON rt.id=t.runtime_id
WHERE seeyon_workflow_run_unsettled(t.status,t.started_at,t.ldap_stop_ack_at,sqlc.arg(require_stop_receipt)::boolean)
ORDER BY t.id;

-- name: SeeyonConfirmWorkflowStoppedRun :one
-- The explicit operator attestation is audited separately from daemon receipts.
-- Cancellation already revoked this dispatch. A stale or unrelated confirmation
-- is a no-op, never permission to stop or replace a current running dispatch.
WITH RECURSIVE scope AS (
 SELECT n.node_id,i.id FROM seeyon_workflow_node n
 JOIN issue i ON i.id=n.issue_id AND i.workspace_id=n.workspace_id
 WHERE n.workspace_id=sqlc.arg(workspace_id) AND n.document_id=sqlc.arg(document_id)
 AND n.state <> 'released' AND NOT (n.state='retired' AND n.reason='workflow_manually_released')
 AND EXISTS(SELECT 1 FROM seeyon_workflow_operation p WHERE p.workspace_id=n.workspace_id AND p.document_id=n.document_id AND p.kind='replan' AND p.state='pending' AND p.payload->'affected_nodes' ? n.node_id)
 UNION
 SELECT s.node_id,i.id FROM scope s JOIN issue i ON i.parent_issue_id=s.id WHERE i.workspace_id=sqlc.arg(workspace_id)
)
UPDATE agent_task_queue t SET ldap_stop_ack_at=clock_timestamp()
WHERE t.workspace_id=sqlc.arg(workspace_id) AND t.id=sqlc.arg(task_id)
 AND t.dispatched_at=sqlc.arg(dispatched_at) AND t.status='cancelled'
 AND t.ldap_stop_ack_at IS NULL AND EXISTS(SELECT 1 FROM scope s WHERE s.id=t.issue_id)
RETURNING t.*;

-- name: SeeyonRetryWorkflowStopRequests :execrows
UPDATE seeyon_workflow_operation SET payload=payload-'stop_retry_at'
WHERE workspace_id=$1 AND document_id=$2 AND kind='replan' AND state='pending';
