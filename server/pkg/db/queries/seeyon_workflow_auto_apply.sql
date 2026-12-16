-- name: SeeyonPendingWorkflowPlanUpdate :one
SELECT * FROM seeyon_workflow_operation WHERE workspace_id=$1 AND document_id=$2 AND kind='replan' AND state='pending' ORDER BY created_at DESC,operation_key DESC LIMIT 1;
-- name: SeeyonSupersedeWorkflowPlanUpdates :exec
UPDATE seeyon_workflow_operation SET state='superseded',updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND kind='replan' AND state='pending';
-- name: SeeyonSetWorkflowPlanUpdatePayload :exec
UPDATE seeyon_workflow_operation SET payload=$4,error=$5,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3 AND kind='replan' AND state='pending';
-- name: SeeyonSetWorkflowPlanStopError :exec
-- The stop RPC returns after commit; a more recent request may already have
-- appended a reason to this pending operation. Preserve its current payload.
UPDATE seeyon_workflow_operation SET error=$4,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3 AND kind='replan' AND state='pending';
-- name: SeeyonCompleteWorkflowPlanUpdate :exec
UPDATE seeyon_workflow_operation SET state='completed',error='',result=$4,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3 AND kind='replan' AND state='pending';
-- name: SeeyonWorkflowPlanUpdateAffectsNode :one
SELECT EXISTS(SELECT 1 FROM seeyon_workflow_operation WHERE workspace_id=$1 AND document_id=$2 AND kind='replan' AND state='pending' AND payload->'affected_nodes' ? sqlc.arg(node_id)::text)::boolean;
-- name: SeeyonWorkflowPlanUpdateRuns :many
WITH RECURSIVE scope AS (
 SELECT n.node_id,i.id FROM seeyon_workflow_node n JOIN issue i ON i.id=n.issue_id AND i.workspace_id=n.workspace_id WHERE n.workspace_id=$1 AND n.document_id=$2 AND n.state <> 'released' AND NOT (n.state='retired' AND n.reason='workflow_manually_released') AND n.node_id=ANY(sqlc.arg(node_ids)::text[])
 UNION
 SELECT s.node_id,i.id FROM scope s JOIN issue i ON i.parent_issue_id=s.id WHERE i.workspace_id=$1
)
SELECT DISTINCT s.node_id,t.id,t.status,COALESCE(r.supplemental,false)::boolean AS supplemental FROM scope s JOIN agent_task_queue t ON t.issue_id=s.id AND t.workspace_id=$1 LEFT JOIN seeyon_workflow_run r ON r.task_id=t.id AND r.workspace_id=$1 WHERE seeyon_workflow_run_unsettled(t.status,t.started_at,t.ldap_stop_ack_at,sqlc.arg(require_stop_receipt)::boolean);
-- name: SeeyonSupersedeAffectedWorkflowPlanOperations :exec
UPDATE seeyon_workflow_operation SET state='superseded',updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND kind<>'replan' AND (node_id='' OR node_id=ANY(sqlc.arg(node_ids)::text[])) AND (state IN ('pending','failed','abandoned') OR (state='working' AND lease_until<now()));
-- name: SeeyonRetagUnaffectedWorkflowPlanOperations :exec
UPDATE seeyon_workflow_operation SET plan_hash=sqlc.arg(plan_hash)::text,payload=jsonb_set(jsonb_set(payload,'{plan_hash}',to_jsonb(sqlc.arg(plan_hash)::text)),'{generation}',to_jsonb(sqlc.arg(generation)::bigint)),updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND kind<>'replan' AND node_id<>'' AND NOT node_id=ANY(sqlc.arg(node_ids)::text[]) AND (state IN ('pending','failed','abandoned') OR (state='working' AND lease_until<now()));

-- name: SeeyonRenameWaitingWorkflowIssue :exec
-- Only follow the generated title until a member edits it. The adoption worker
-- retries a busy row without waiting on an issue writer holding the first lock.
WITH original AS (
    SELECT i.id FROM issue i
    WHERE i.workspace_id = sqlc.arg(workspace_id) AND i.id = sqlc.arg(issue_id)
      AND i.parent_issue_id = sqlc.arg(parent_id)::uuid AND i.title = sqlc.arg(previous_title)
      AND EXISTS (
        SELECT 1 FROM seeyon_workflow_operation o
        WHERE o.workspace_id = i.workspace_id AND o.document_id = sqlc.arg(document_id)
          AND o.node_id = sqlc.arg(node_id) AND o.kind = 'create' AND o.state = 'completed'
          AND o.result->>'issue_id' = i.id::text
      )
    FOR NO KEY UPDATE OF i NOWAIT
)
UPDATE issue i SET title = sqlc.arg(new_title), revision = i.revision + 1, updated_at = now()
FROM original WHERE i.workspace_id = sqlc.arg(workspace_id) AND i.id = original.id;
