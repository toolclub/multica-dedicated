-- name: SeeyonCurrentWorkflowRunStates :many
-- Follow the exact retry/rerun chain and ordering from SeeyonLatestWorkflowNodeRun.
-- Keep the primary binding as the lookup key, excluding unrelated contributors.
WITH RECURSIVE candidates AS MATERIALIZED (
SELECT n.run_id,t.id,t.status,t.retry_of_task_id,t.rerun_of_task_id,t.created_at
FROM seeyon_workflow_node n
JOIN seeyon_workflow_run r ON r.workspace_id = n.workspace_id AND r.document_id = n.document_id
    AND r.node_id = n.node_id AND r.round = n.round AND r.dispatch_epoch = n.dispatch_epoch
JOIN agent_task_queue t ON t.id = r.task_id
WHERE n.workspace_id = $1 AND n.document_id = $2 AND n.run_id IS NOT NULL
), attempts AS (
 SELECT t.run_id,t.id,0 AS depth,ARRAY[t.id] AS path FROM candidates t WHERE t.id=t.run_id
 UNION ALL
 SELECT t.run_id,t.id,a.depth+1,a.path||t.id FROM candidates t JOIN attempts a ON a.run_id=t.run_id
    AND (t.retry_of_task_id=a.id OR t.rerun_of_task_id=a.id) WHERE a.depth<100 AND NOT t.id=ANY(a.path)
)
SELECT DISTINCT ON (t.run_id) t.run_id,t.status FROM candidates t JOIN attempts a ON a.id=t.id
ORDER BY t.run_id,a.depth DESC,t.created_at DESC,t.id DESC;

-- name: SeeyonWorkflowStatusContexts :many
SELECT n.issue_id, n.document_id, n.node_id, n.round, n.dispatch_epoch, n.state, n.status_disposition, i.revision AS issue_revision
FROM seeyon_workflow_node n
JOIN issue i ON i.id = n.issue_id AND i.workspace_id = n.workspace_id
JOIN seeyon_workflow_document d ON d.id = n.document_id AND d.workspace_id = n.workspace_id
WHERE n.workspace_id = $1 AND n.issue_id = ANY(sqlc.arg(issue_ids)::uuid[])
    AND d.deleted_at IS NULL AND n.state NOT IN ('released', 'retired');

-- name: SeeyonWorkflowParticipation :many
-- Count confirmed node decisions, not API attempts, plan updates or prose.
SELECT o.node_id,
    count(*) FILTER (WHERE o.kind IN ('accept','accept_evidence') AND o.payload->>'actor_type'='member') AS member_accepts,
    count(*) FILTER (WHERE o.kind='rework' AND o.payload->>'actor_type'='member') AS member_reworks,
    count(*) FILTER (WHERE o.kind IN ('accept','accept_evidence') AND o.payload->>'actor_type'='agent') AS agent_accepts,
    count(*) FILTER (WHERE o.kind='rework' AND o.payload->>'actor_type'='agent') AS agent_reworks
FROM seeyon_workflow_operation o
WHERE o.workspace_id=$1 AND o.document_id=$2 AND o.node_id<>''
  AND o.state='completed' AND o.kind IN ('accept','accept_evidence','rework')
  AND o.payload->>'actor_type' IN ('member','agent')
  AND o.payload->>'amendment' IS DISTINCT FROM 'true'
GROUP BY o.node_id ORDER BY o.node_id;
