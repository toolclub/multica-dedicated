-- name: SeeyonWorkflowNodeChangeReceipts :many
SELECT operation_key,kind,state,
 GREATEST(COALESCE((payload->>'node_change_version')::bigint,0),COALESCE((result->>'node_change_version')::bigint,0))::bigint AS node_change_version
FROM seeyon_workflow_operation
WHERE workspace_id=sqlc.arg(workspace_id) AND document_id=sqlc.arg(document_id)
 AND kind IN ('rework','replan','retry','takeover') AND state<>'superseded'
 AND payload->>'request_only' IS DISTINCT FROM 'true'
 AND (node_id=sqlc.arg(node_id)::text OR payload->'affected_nodes' ? sqlc.arg(node_id)::text);

-- name: SeeyonSetWorkflowRequestContext :exec
UPDATE seeyon_workflow_execution SET request_context=$3 WHERE workspace_id=$1 AND document_id=$2;

-- name: SeeyonHasUnversionedWorkflowAmendment :one
-- Older CLIs identify a request by execution version, node and reason alone.
SELECT EXISTS(SELECT 1 FROM seeyon_workflow_operation
 WHERE workspace_id=$1 AND document_id=$2 AND node_id=$3 AND kind='rework'
 AND starts_with(operation_key, sqlc.arg(key_prefix)::text)
 AND right(operation_key,2)=':0' AND state='completed'
) AS recorded;

-- name: SeeyonLockReworkIssue :exec
-- Follow GuardIssueUpdate's lock order before merging a reason can write a comment.
SELECT i.id FROM issue i JOIN seeyon_workflow_node n ON n.workspace_id=i.workspace_id AND n.issue_id=i.id
WHERE n.workspace_id=$1 AND n.document_id=$2 AND n.node_id=$3 FOR UPDATE OF i;

-- name: SeeyonLockReworkDeliveryTarget :one
-- A queued run reads the new instructions during claim. Serialize that boundary with this write.
-- Once claimed, only lock providers eligible for CreateTaskSupplement.
-- In particular, Qoder's start/finish path locks the task before its Issue.
SELECT t.status,t.runtime_id,t.agent_id
FROM agent_task_queue t JOIN issue i ON i.id=t.issue_id
LEFT JOIN agent_runtime r ON r.id=t.runtime_id
WHERE t.id=sqlc.arg(task_id) AND i.workspace_id=sqlc.arg(workspace_id) AND t.issue_id=sqlc.arg(issue_id)
 AND (t.workspace_id IS NULL OR t.workspace_id=i.workspace_id)
 AND (t.status='queued' OR (t.status IN ('dispatched','waiting_local_directory','running')
      AND r.provider IN ('codex','claude','grok','cursor','kiro')))
FOR UPDATE OF t;

-- name: SeeyonCurrentReworkDeliveries :many
SELECT op.node_id, (op.payload->>'reason')::text AS reason,
  CASE
    WHEN s.status='delivered' THEN 'delivered'
    WHEN s.status IN ('pending','delivering') THEN 'pending'
    WHEN s.status='failed' AND s.failure_reason NOT IN ('turn_ended','turn_not_started') THEN 'failed'
    ELSE 'not_delivered'
  END::text AS status
FROM seeyon_workflow_operation op
JOIN seeyon_workflow_node n ON n.workspace_id=op.workspace_id AND n.document_id=op.document_id
 AND n.node_id=op.node_id AND n.round=op.round
LEFT JOIN task_supplement s ON s.workspace_id=op.workspace_id AND s.issue_id=n.issue_id
 AND s.task_id=(op.result->>'delivery_task_id')::uuid AND s.comment_id=(op.result->>'delivery_comment_id')::uuid
WHERE op.workspace_id=$1 AND op.document_id=$2 AND op.kind='rework' AND op.result ? 'delivery_task_id'
ORDER BY op.created_at,op.operation_key;

-- name: SeeyonTaskWorkflowReceipts :many
-- Report only operations attributed to this task. Do not replay full evidence into the model.
SELECT o.node_id,o.round,o.kind,o.state,COALESCE(o.payload->>'amendment','')::text AS amendment
FROM seeyon_workflow_operation o
WHERE o.workspace_id=sqlc.arg(workspace_id) AND o.document_id=sqlc.arg(document_id)
 AND o.payload->>'source_task_id'=sqlc.arg(task_id)::uuid::text
 AND o.kind IN ('accept','accept_evidence','rework','retry','takeover','replan')
ORDER BY o.created_at DESC,o.operation_key DESC LIMIT 12;
