-- name: SeeyonGetWorkflowExecution :one
SELECT * FROM seeyon_workflow_execution WHERE workspace_id=$1 AND document_id=$2;
-- name: SeeyonWorkflowLockWorkspace :one
SELECT id FROM workspace WHERE id=$1 FOR KEY SHARE;
-- name: SeeyonLockWorkflowWorkspaceDocuments :many
SELECT id FROM seeyon_workflow_document WHERE workspace_id=$1 ORDER BY id FOR UPDATE;
-- name: SeeyonLockWorkflowWorkspaceExecutions :many
SELECT document_id FROM seeyon_workflow_execution WHERE workspace_id=$1 ORDER BY document_id FOR UPDATE;
-- name: SeeyonLockWorkflowExecution :one
SELECT * FROM seeyon_workflow_execution WHERE workspace_id=$1 AND document_id=$2 FOR UPDATE;
-- name: SeeyonCreateWorkflowExecution :one
INSERT INTO seeyon_workflow_execution(workspace_id,document_id,plan_hash,graph,confirmed_by,credential_sharing_confirmed,request_context,state) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING *;
-- name: SeeyonApplyWorkflowExecutionCommand :one
UPDATE seeyon_workflow_execution SET state=$3,reason=$4,version=version+1,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 RETURNING *;
-- name: SeeyonReplanWorkflowExecution :one
UPDATE seeyon_workflow_execution SET plan_hash=$3,graph=$4,credential_sharing_confirmed=$6,request_context=$7,state=$8,reason=$9,generation=generation+1,version=version+1,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND confirmed_by=$5 RETURNING *;
-- name: SeeyonLockWorkflowCreation :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(operation_key)::text,0));
-- name: SeeyonLockWorkflowTaskOwners :one
SELECT lock_task_owner_rows(sqlc.narg(agent_id)::uuid,sqlc.narg(issue_id)::uuid,sqlc.narg(runtime_id)::uuid,sqlc.narg(workspace_id)::uuid)::boolean;
-- name: SeeyonWorkflowMemberReplyIssueStatus :one
SELECT i.status FROM issue i JOIN comment c ON c.issue_id=i.id AND c.workspace_id=i.workspace_id
WHERE i.workspace_id=sqlc.arg(workspace_id) AND i.id=sqlc.arg(issue_id) AND c.id=sqlc.arg(comment_id) AND c.author_type='member' AND c.deleted_at IS NULL;

-- name: SeeyonSetWorkflowNodeRun :one
UPDATE seeyon_workflow_node SET run_id=$5,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND node_id=$3 AND round=$4 AND dispatch_epoch=sqlc.arg(dispatch_epoch)::bigint AND run_id IS NULL RETURNING *;
-- name: SeeyonStampWorkflowPromotion :one
UPDATE seeyon_workflow_node SET dispatched_issue_revision=$5,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND node_id=$3 AND round=$4 AND dispatch_epoch=sqlc.arg(dispatch_epoch)::bigint AND dispatched_issue_revision=0 RETURNING *;
-- name: SeeyonListWorkflowExecutionNodes :many
SELECT * FROM seeyon_workflow_node WHERE workspace_id=$1 AND document_id=$2 ORDER BY node_id;
-- name: SeeyonGetWorkflowExecutionNodeForIssue :one
SELECT * FROM seeyon_workflow_node WHERE workspace_id=$1 AND issue_id=$2;
-- name: SeeyonWorkflowNodeForIssue :one
SELECT n.*,e.plan_hash,e.state AS execution_state,e.graph,e.confirmed_by FROM seeyon_workflow_node n JOIN seeyon_workflow_execution e ON e.workspace_id=n.workspace_id AND e.document_id=n.document_id WHERE n.workspace_id=$1 AND n.issue_id=$2;
-- name: SeeyonWorkflowNodeForDescendantIssue :one
WITH RECURSIVE ancestors AS (
 SELECT i.id,i.parent_issue_id,ARRAY[i.id] AS path,0 AS depth FROM issue i WHERE i.workspace_id=$1 AND i.id=$2
 UNION ALL
 SELECT p.id,p.parent_issue_id,a.path||p.id,a.depth+1 FROM issue p JOIN ancestors a ON p.id=a.parent_issue_id WHERE p.workspace_id=$1 AND NOT p.id=ANY(a.path)
)
SELECT n.*,e.plan_hash,e.state AS execution_state,e.graph,e.confirmed_by FROM ancestors a JOIN seeyon_workflow_node n ON n.workspace_id=$1 AND n.issue_id=a.id JOIN seeyon_workflow_execution e ON e.workspace_id=n.workspace_id AND e.document_id=n.document_id ORDER BY a.depth LIMIT 1;
-- name: SeeyonLockWorkflowNodeForDescendantIssue :one
WITH RECURSIVE ancestors AS (
 SELECT i.id,i.parent_issue_id,ARRAY[i.id] AS path,0 AS depth FROM issue i WHERE i.workspace_id=$1 AND i.id=$2
 UNION ALL
 SELECT p.id,p.parent_issue_id,a.path||p.id,a.depth+1 FROM issue p JOIN ancestors a ON p.id=a.parent_issue_id WHERE p.workspace_id=$1 AND NOT p.id=ANY(a.path)
)
SELECT n.*,e.plan_hash,e.state AS execution_state,e.graph,e.confirmed_by FROM ancestors a JOIN seeyon_workflow_node n ON n.workspace_id=$1 AND n.issue_id=a.id JOIN seeyon_workflow_execution e ON e.workspace_id=n.workspace_id AND e.document_id=n.document_id ORDER BY a.depth LIMIT 1 FOR UPDATE OF n;
-- name: SeeyonGetWorkflowRun :one
SELECT * FROM seeyon_workflow_run WHERE task_id=$1;
-- name: SeeyonWorkflowNodeHasFailedContributor :one
SELECT EXISTS(SELECT 1 FROM (
 SELECT DISTINCT ON (t.agent_id) t.status FROM seeyon_workflow_run r JOIN agent_task_queue t ON t.id=r.task_id
 WHERE r.workspace_id=$1 AND r.document_id=$2 AND r.node_id=$3 AND r.round=$4 AND r.dispatch_epoch=$5 AND NOT r.supplemental
 ORDER BY t.agent_id,t.created_at DESC,t.id DESC
) latest WHERE status IN ('failed','cancelled'))::boolean;
-- name: SeeyonLatestWorkflowNodeRun :one
WITH RECURSIVE candidates AS MATERIALIZED (
 SELECT t.id,t.status,t.retry_of_task_id,t.rerun_of_task_id,t.created_at FROM seeyon_workflow_run r JOIN agent_task_queue t ON t.id=r.task_id
 WHERE r.workspace_id=$1 AND r.document_id=$2 AND r.node_id=$3 AND r.round=$4 AND r.dispatch_epoch=sqlc.arg(dispatch_epoch)::bigint
), attempts AS (
 SELECT t.id,0 AS depth,ARRAY[t.id] AS path FROM candidates t WHERE t.id=sqlc.arg(primary_run_id)::uuid
 UNION ALL
 SELECT t.id,a.depth+1,a.path||t.id FROM candidates t JOIN attempts a ON t.retry_of_task_id=a.id OR t.rerun_of_task_id=a.id WHERE a.depth<100 AND NOT t.id=ANY(a.path)
)
SELECT t.id,t.status FROM candidates t JOIN attempts a ON a.id=t.id ORDER BY a.depth DESC,t.created_at DESC,t.id DESC LIMIT 1;
-- name: SeeyonLockWorkflowNodeForIssue :one
SELECT n.*,e.plan_hash,e.state AS execution_state,e.graph,e.confirmed_by FROM seeyon_workflow_node n JOIN seeyon_workflow_execution e ON e.workspace_id=n.workspace_id AND e.document_id=n.document_id WHERE n.workspace_id=$1 AND n.issue_id=$2 FOR UPDATE OF n;
-- name: SeeyonLockWorkflowExecutionNodes :many
SELECT * FROM seeyon_workflow_node WHERE workspace_id=$1 AND document_id=$2 ORDER BY node_id FOR UPDATE;
-- name: SeeyonBindWorkflowRun :exec
INSERT INTO seeyon_workflow_run(task_id,workspace_id,document_id,node_id,round,dispatch_epoch,member_reply_issue_revision)
VALUES ($1,$2,$3,$4,$5,$6, CASE WHEN sqlc.arg(capture_member_reply)::boolean THEN (
 SELECT i.revision FROM agent_task_queue t
 JOIN comment c ON c.id=t.trigger_comment_id AND c.workspace_id=$2 AND c.author_type='member' AND c.deleted_at IS NULL
 JOIN issue i ON i.id=t.issue_id AND i.id=c.issue_id AND i.workspace_id=$2
 WHERE t.id=$1 AND i.updated_at<=c.created_at
) END) ON CONFLICT(task_id) DO NOTHING;
-- name: SeeyonBindSupplementalWorkflowRun :exec
INSERT INTO seeyon_workflow_run(task_id,workspace_id,document_id,node_id,round,dispatch_epoch,supplemental) VALUES ($1,$2,$3,$4,$5,$6,true) ON CONFLICT(task_id) DO NOTHING;
-- name: SeeyonPutWorkflowExecutionNode :one
INSERT INTO seeyon_workflow_node(workspace_id,document_id,node_id,round,issue_id,run_id,state,reason,input_rounds,accepted_run_id,accepted_issue_revision,dispatched_issue_revision,dispatch_epoch,status_disposition,retained_from_round)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
ON CONFLICT(workspace_id,document_id,node_id) DO UPDATE SET round=EXCLUDED.round,issue_id=EXCLUDED.issue_id,run_id=EXCLUDED.run_id,state=EXCLUDED.state,reason=EXCLUDED.reason,input_rounds=EXCLUDED.input_rounds,accepted_run_id=EXCLUDED.accepted_run_id,accepted_issue_revision=EXCLUDED.accepted_issue_revision,dispatched_issue_revision=EXCLUDED.dispatched_issue_revision,dispatch_epoch=EXCLUDED.dispatch_epoch,status_disposition=EXCLUDED.status_disposition,retained_from_round=EXCLUDED.retained_from_round,updated_at=now() RETURNING *;
-- name: SeeyonCreateWorkflowOperation :one
INSERT INTO seeyon_workflow_operation(workspace_id,document_id,operation_key,node_id,round,kind,payload,plan_hash,dispatch_epoch) VALUES ($1,$2,$3,$4,$5,$6,$7,COALESCE($7::jsonb->>'plan_hash',''),COALESCE(($7::jsonb->>'dispatch_epoch')::bigint,0)) ON CONFLICT(workspace_id,document_id,operation_key) DO UPDATE SET operation_key=EXCLUDED.operation_key RETURNING *;
-- name: SeeyonListWorkflowOperations :many
SELECT * FROM seeyon_workflow_operation WHERE workspace_id=$1 AND document_id=$2 ORDER BY created_at,operation_key;
-- name: SeeyonLatestWorkflowFailure :one
SELECT COALESCE((
 SELECT o.error FROM seeyon_workflow_operation o JOIN seeyon_workflow_execution e ON e.workspace_id=o.workspace_id AND e.document_id=o.document_id
 WHERE o.workspace_id=$1 AND o.document_id=$2 AND (o.state IN ('failed','abandoned') OR (o.state='superseded' AND o.error='workflow_acceptance_stale' AND EXISTS(SELECT 1 FROM seeyon_workflow_node stale WHERE stale.workspace_id=o.workspace_id AND stale.document_id=o.document_id AND stale.node_id=o.node_id AND stale.round=o.round AND stale.dispatch_epoch=o.dispatch_epoch AND stale.reason=o.error))) AND o.plan_hash=e.plan_hash
 AND (o.node_id='' OR EXISTS(SELECT 1 FROM seeyon_workflow_node n WHERE n.workspace_id=o.workspace_id AND n.document_id=o.document_id AND n.node_id=o.node_id AND n.round=o.round AND n.dispatch_epoch=o.dispatch_epoch AND n.state NOT IN ('accepted','retired')))
 ORDER BY o.updated_at DESC,o.operation_key DESC LIMIT 1
),'')::text AS blocker;
-- name: SeeyonRecordWorkflowOperation :exec
UPDATE seeyon_workflow_operation SET state='completed',result=$4,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3;
-- name: SeeyonClaimWorkflowOperation :one
UPDATE seeyon_workflow_operation SET state='working',attempts=attempts+1,lease_until=now()+interval '2 minutes',updated_at=now()
WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3 AND state IN ('pending','working','failed') AND (lease_until IS NULL OR lease_until<now()) RETURNING *;
-- name: SeeyonFinishWorkflowOperation :exec
UPDATE seeyon_workflow_operation SET state=CASE WHEN sqlc.arg(state)::text='failed' AND attempts>=10 THEN 'abandoned' ELSE sqlc.arg(state)::text END,result=sqlc.arg(result),error=sqlc.arg(error),lease_until=CASE WHEN sqlc.arg(state)::text='failed' AND attempts<10 THEN now()+interval '30 seconds' ELSE NULL END,updated_at=now()
WHERE workspace_id=sqlc.arg(workspace_id) AND document_id=sqlc.arg(document_id) AND operation_key=sqlc.arg(operation_key) AND state='working' AND attempts=sqlc.arg(attempts);
-- name: SeeyonWorkflowExecutionFacts :many
WITH RECURSIVE descendants AS (
 SELECT i.id AS root,i.id,ARRAY[i.id] AS path,0 AS depth FROM issue i WHERE i.workspace_id=$1 AND i.id=ANY(sqlc.arg(issue_ids)::uuid[])
 UNION ALL
 SELECT d.root,c.id,d.path||c.id,d.depth+1 FROM issue c JOIN descendants d ON c.parent_issue_id=d.id WHERE c.workspace_id=$1 AND NOT c.id=ANY(d.path)
)
SELECT i.id,i.number,i.title,i.status,CASE WHEN i.status IN ('backlog','todo','in_progress','in_review','done','cancelled','blocked') THEN i.status WHEN s.category='done' THEN 'done' WHEN s.category='closed' THEN 'cancelled' ELSE i.status END::text AS effective_status,i.revision,i.assignee_type,i.assignee_id,i.project_id,i.in_review_at,
 COALESCE(w.issue_prefix,'') || '-' || i.number::text AS identifier,
 COALESCE(s.category,i.status)::text AS category,
 (SELECT count(*) FROM agent_task_queue t JOIN descendants d ON d.id=t.issue_id WHERE d.root=i.id AND seeyon_workflow_run_unsettled(t.status,t.started_at,t.ldap_stop_ack_at,sqlc.arg(require_stop_receipt)::boolean))::integer AS unsettled_runs,
 (SELECT count(*) FROM agent_task_queue t JOIN descendants d ON d.id=t.issue_id JOIN seeyon_workflow_run r ON r.task_id=t.id AND r.workspace_id=$1 AND r.supplemental WHERE d.root=i.id AND seeyon_workflow_run_unsettled(t.status,t.started_at,t.ldap_stop_ack_at,sqlc.arg(require_stop_receipt)::boolean))::integer AS supplemental_runs
FROM issue i JOIN workspace w ON w.id=i.workspace_id LEFT JOIN issue_status s ON s.workspace_id=i.workspace_id AND s.key=i.status
WHERE i.workspace_id=$1 AND i.id=ANY(sqlc.arg(issue_ids)::uuid[]);
-- name: SeeyonDeleteWorkflowExecutionRuns :exec
DELETE FROM seeyon_workflow_run WHERE workspace_id=$1;
-- name: SeeyonDeleteWorkflowExecutionOperations :exec
DELETE FROM seeyon_workflow_operation WHERE workspace_id=$1;
-- name: SeeyonDeleteWorkflowExecutionNodes :exec
DELETE FROM seeyon_workflow_node WHERE workspace_id=$1;
-- name: SeeyonDeleteWorkflowExecutions :exec
DELETE FROM seeyon_workflow_execution WHERE workspace_id=$1;
-- name: SeeyonWorkflowRequestContext :one
WITH scoped_messages AS (
 SELECT m.id,m.task_id,m.role,m.content,m.created_at
 FROM chat_message m
 JOIN chat_session c ON c.id=m.chat_session_id AND c.workspace_id=sqlc.arg(workspace_id)
 JOIN seeyon_workflow_task_snapshot s ON s.task_id=m.task_id
 WHERE m.chat_session_id=sqlc.arg(chat_session_id)
 AND (s.workspace_id IS NULL OR s.workspace_id=c.workspace_id)
 AND COALESCE(s.proposal_document_id,s.document_id)=sqlc.arg(document_id)::uuid
), proposal AS (
 SELECT content,created_at FROM scoped_messages WHERE role='assistant' ORDER BY created_at DESC,id DESC LIMIT 1
), human_messages AS (
 SELECT content,created_at,row_number() OVER (ORDER BY created_at DESC,id DESC) AS recent,count(*) OVER () AS total
 FROM scoped_messages WHERE role='user' AND (created_at<=(SELECT created_at FROM proposal) OR task_id=sqlc.narg(current_task_id)::uuid)
)
SELECT COALESCE((SELECT content FROM proposal),'')::text AS proposal,
 COALESCE((SELECT string_agg(content,E'\n\n' ORDER BY created_at) FROM human_messages WHERE recent<=20 OR recent=total),'')::text AS requests;
-- name: SeeyonWorkflowQuickCreateRequest :one
SELECT COALESCE(t.context->>'prompt','')::text AS prompt
FROM seeyon_workflow_task_snapshot s
JOIN agent_task_queue t ON t.id=s.task_id
JOIN seeyon_workflow_document d ON d.id=s.document_id AND d.workspace_id=s.workspace_id
WHERE s.workspace_id=sqlc.arg(workspace_id) AND s.document_id=sqlc.arg(document_id) AND d.owner_id=sqlc.arg(owner_id)
 AND t.workspace_id=d.workspace_id AND t.originator_user_id=d.owner_id
 AND t.chat_session_id IS NULL AND t.issue_id IS NULL
 AND t.context->>'type'='quick_create'
 AND t.context->>'workspace_id'=d.workspace_id::text AND t.context->>'requester_id'=d.owner_id::text
 AND jsonb_typeof(t.context->'prompt')='string' AND btrim(t.context->>'prompt')<>''
ORDER BY t.created_at DESC,t.id DESC LIMIT 1;

-- name: SeeyonSetWorkflowExecutionState :one
WITH changed AS (UPDATE seeyon_workflow_execution x SET state=$3,reason=$4,updated_at=now() WHERE x.workspace_id=$1 AND x.document_id=$2 AND (x.state<>$3 OR x.reason<>$4) RETURNING x.*) SELECT * FROM changed UNION ALL SELECT * FROM seeyon_workflow_execution e WHERE e.workspace_id=$1 AND e.document_id=$2 AND NOT EXISTS(SELECT 1 FROM changed);
-- name: SeeyonBumpWorkflowGeneration :exec
UPDATE seeyon_workflow_execution SET generation=generation+1,updated_at=now() WHERE workspace_id=$1 AND document_id=$2;
-- name: SeeyonTryLockWorkflowExecution :one
SELECT * FROM seeyon_workflow_execution WHERE workspace_id=$1 AND document_id=$2 FOR UPDATE SKIP LOCKED;
-- name: SeeyonHasWorkingWorkflowOperation :one
SELECT EXISTS(SELECT 1 FROM seeyon_workflow_operation WHERE workspace_id=$1 AND document_id=$2 AND state='working' AND (lease_until IS NULL OR lease_until>now()))::boolean;
-- name: SeeyonListWorkflowOperationMetadata :many
SELECT o.operation_key,o.node_id,o.round,o.kind,o.state,o.attempts,o.plan_hash,o.dispatch_epoch,COALESCE(o.lease_until>now(),false)::boolean AS leased,
 -- The native rerun handler persisted this exact refusal on a blocked start.
 (o.kind='start' AND o.state='abandoned' AND o.error='the issue is waiting for unfinished blockers'
  AND o.operation_key NOT LIKE '%:unblocked')::boolean AS exhausted_by_blocker,
 -- A blocker added before promotion advanced the Issue revision. Recover
 -- only the original dispatch for the same Issue with a recorded wait.
 (o.kind='start' AND o.state='abandoned' AND o.error='revision_conflict'
  AND o.operation_key NOT LIKE '%:unblocked' AND NOT (o.payload ? 'start_issue')
  AND EXISTS (
    SELECT 1 FROM seeyon_workflow_node n
    JOIN issue_wakeup w ON w.workspace_id=n.workspace_id AND w.issue_id=n.issue_id AND w.system_rule='blockers_done'
    WHERE n.workspace_id=o.workspace_id AND n.document_id=o.document_id AND n.node_id=o.node_id
      AND n.round=o.round AND n.dispatch_epoch=o.dispatch_epoch AND n.issue_id::text=o.payload->>'issue_id'
      AND n.dispatched_issue_revision=0 AND n.run_id IS NULL
  ))::boolean AS exhausted_by_revision
FROM seeyon_workflow_operation o
WHERE o.workspace_id=$1 AND o.document_id=$2 AND o.kind<>'replan' AND (o.state='working'
 OR (o.node_id='' AND EXISTS(SELECT 1 FROM seeyon_workflow_execution e WHERE e.workspace_id=o.workspace_id AND e.document_id=o.document_id AND e.plan_hash=o.plan_hash))
 OR EXISTS(SELECT 1 FROM seeyon_workflow_node n WHERE n.workspace_id=o.workspace_id AND n.document_id=o.document_id AND n.node_id=o.node_id AND n.round=o.round AND n.dispatch_epoch=o.dispatch_epoch))
ORDER BY o.created_at,o.operation_key;
-- name: SeeyonSupersedeBlockedWorkflowStart :execrows
-- The caller holds the execution and node locks and creates the replacement
-- under a distinct key in this transaction. Keep the original fencing counter.
UPDATE seeyon_workflow_operation SET state='superseded',updated_at=now()
WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3 AND state='abandoned' AND kind='start';
-- name: SeeyonGetWorkflowOperation :one
SELECT * FROM seeyon_workflow_operation WHERE workspace_id=$1 AND document_id=$2 AND operation_key=$3;
-- name: SeeyonCancelWorkflowNodeOperations :exec
UPDATE seeyon_workflow_operation SET state='superseded',updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND kind<>'replan' AND (node_id='' OR node_id=ANY(sqlc.arg(node_ids)::text[])) AND (state IN ('pending','failed','abandoned') OR (state='working' AND lease_until<now()));
-- name: SeeyonBindWorkflowNodeIssue :one
UPDATE seeyon_workflow_node SET issue_id=$5,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND node_id=$3 AND round=$4 AND dispatch_epoch=sqlc.arg(dispatch_epoch)::bigint AND (issue_id IS NULL OR issue_id=$5) RETURNING *;
-- name: SeeyonDeleteWorkflowRunsForIssue :exec
DELETE FROM seeyon_workflow_run r WHERE r.workspace_id=$1 AND r.task_id IN (SELECT id FROM agent_task_queue WHERE workspace_id=$1 AND issue_id=$2);
-- name: SeeyonDeleteWorkflowSnapshotsForIssue :exec
DELETE FROM seeyon_workflow_task_snapshot s WHERE s.workspace_id=$1 AND s.task_id IN (SELECT id FROM agent_task_queue WHERE workspace_id=$1 AND issue_id=$2);
-- name: SeeyonDeleteWorkflowSnapshotsForChat :exec
DELETE FROM seeyon_workflow_task_snapshot s WHERE s.workspace_id=$1 AND s.task_id IN (SELECT id FROM agent_task_queue WHERE workspace_id=$1 AND chat_session_id=$2);
-- name: SeeyonDeleteWorkflowRunsForChat :exec
DELETE FROM seeyon_workflow_run r WHERE r.workspace_id=$1 AND r.task_id IN (SELECT id FROM agent_task_queue WHERE workspace_id=$1 AND chat_session_id=$2);
-- name: SeeyonWorkflowIssueGuardRelevant :one
WITH RECURSIVE ancestors AS (
 SELECT i.id,i.parent_issue_id,ARRAY[i.id] AS path FROM issue i WHERE i.workspace_id=$1 AND i.id=$2
 UNION ALL SELECT p.id,p.parent_issue_id,a.path||p.id FROM issue p JOIN ancestors a ON p.id=a.parent_issue_id WHERE p.workspace_id=$1 AND NOT p.id=ANY(a.path)
)
SELECT (COALESCE((SELECT c.enabled FROM seeyon_workflow_config c WHERE c.workspace_id=$1),false)
 OR EXISTS(SELECT 1 FROM seeyon_workflow_document d JOIN ancestors a ON a.id=d.issue_id WHERE d.workspace_id=$1 AND d.deleted_at IS NULL)
 OR EXISTS(SELECT 1 FROM seeyon_workflow_node n JOIN ancestors a ON a.id=n.issue_id WHERE n.workspace_id=$1))::boolean;
-- name: SeeyonCompactOldWorkflowOperationReceipts :exec
WITH candidates AS (SELECT o.workspace_id,o.document_id,o.operation_key FROM seeyon_workflow_operation o WHERE o.state IN ('completed','superseded') AND (o.updated_at<now()-interval '30 days' OR EXISTS(SELECT 1 FROM seeyon_workflow_node n WHERE n.workspace_id=o.workspace_id AND n.document_id=o.document_id AND n.node_id=o.node_id AND (n.round>o.round OR n.dispatch_epoch>o.dispatch_epoch))) AND (payload ? 'request_context' OR payload ? 'workflow_description' OR payload ? 'node') ORDER BY o.updated_at LIMIT 200 FOR UPDATE OF o SKIP LOCKED)
UPDATE seeyon_workflow_operation o SET payload=payload-'request_context'-'workflow_description'-'node' FROM candidates c WHERE o.workspace_id=c.workspace_id AND o.document_id=c.document_id AND o.operation_key=c.operation_key;
-- name: SeeyonWorkflowDocumentsForIssueDeletion :many
SELECT d.id,d.workspace_id FROM seeyon_workflow_document d
WHERE d.workspace_id=sqlc.arg(workspace_id) AND (d.issue_id=ANY(sqlc.arg(issue_ids)::uuid[]) OR EXISTS(SELECT 1 FROM seeyon_workflow_node n WHERE n.workspace_id=d.workspace_id AND n.document_id=d.id AND n.issue_id=ANY(sqlc.arg(issue_ids)::uuid[]))
 OR EXISTS(SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(d.graph->'nodes')='array' THEN d.graph->'nodes' ELSE '[]'::jsonb END) AS linked(node) JOIN unnest(sqlc.arg(issue_ids)::uuid[]) AS deleting(id) ON linked.node->>'issue_id'=deleting.id::text)
 OR EXISTS(SELECT 1 FROM seeyon_workflow_revision r CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(r.graph->'nodes')='array' THEN r.graph->'nodes' ELSE '[]'::jsonb END) AS linked(node) JOIN unnest(sqlc.arg(issue_ids)::uuid[]) AS deleting(id) ON linked.node->>'issue_id'=deleting.id::text WHERE r.document_id=d.id AND r.revision=d.active_revision)
) ORDER BY d.id;
-- name: SeeyonRetryAbandonedWorkflowOperations :many
UPDATE seeyon_workflow_operation o SET state='pending',lease_until=NULL,error='',updated_at=now()
FROM seeyon_workflow_execution e WHERE e.workspace_id=$1 AND e.document_id=$2 AND o.workspace_id=e.workspace_id AND o.document_id=e.document_id AND o.state='abandoned' AND o.plan_hash=e.plan_hash
AND e.state<>'completed' AND ((o.node_id='' AND COALESCE((o.payload->>'generation')::bigint,0)=e.generation) OR EXISTS(SELECT 1 FROM seeyon_workflow_node n WHERE n.workspace_id=o.workspace_id AND n.document_id=o.document_id AND n.node_id=o.node_id AND n.round=o.round AND n.dispatch_epoch=o.dispatch_epoch AND n.state NOT IN ('accepted','retired','released')))
RETURNING o.operation_key,o.node_id,o.kind,o.round;
-- name: SeeyonGetWorkflowExecutionNode :one
SELECT * FROM seeyon_workflow_node WHERE workspace_id=$1 AND document_id=$2 AND node_id=$3;
-- name: SeeyonDeleteWorkflowRunTokensForChat :exec
DELETE FROM task_token token USING seeyon_workflow_run r,agent_task_queue t
WHERE token.task_id=r.task_id AND t.id=r.task_id AND r.workspace_id=$1 AND t.workspace_id=$1 AND t.chat_session_id=$2;
-- name: SeeyonCancelWorkflowDispatchOperations :exec
UPDATE seeyon_workflow_operation SET state='superseded',updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND node_id=$3 AND (state IN ('pending','failed','abandoned') OR (state='working' AND lease_until<now()));
-- name: SeeyonCancelUnstartedSupersededIssueRuns :many
WITH stale AS (
 SELECT t.id FROM seeyon_workflow_node n JOIN seeyon_workflow_run r
  ON r.workspace_id=n.workspace_id AND r.document_id=n.document_id AND r.node_id=n.node_id
 JOIN agent_task_queue t ON t.id=r.task_id AND t.workspace_id=n.workspace_id
 WHERE n.workspace_id=sqlc.arg(workspace_id) AND n.issue_id=sqlc.arg(issue_id)
  AND t.status IN ('queued','deferred','dispatched') AND t.started_at IS NULL
  AND (r.round<>n.round OR r.dispatch_epoch<>n.dispatch_epoch)
 FOR UPDATE OF t SKIP LOCKED
)
UPDATE agent_task_queue t
SET status='cancelled',completed_at=now(),prepare_lease_expires_at=NULL,
    cancelled_by_type='system',cancelled_by_id=NULL,cancelled_by_name=NULL
FROM stale WHERE t.id=stale.id
RETURNING t.*;
-- name: SeeyonWithdrawQueuedWorkflowDependents :many
WITH ready_to_withdraw AS (
 SELECT t.id,n.node_id FROM seeyon_workflow_node n JOIN agent_task_queue t ON t.id=n.run_id
 WHERE n.workspace_id=sqlc.arg(workspace_id) AND n.document_id=sqlc.arg(document_id)
  AND n.state IN ('ready','running') AND n.input_rounds->>sqlc.arg(source_node_id)::text=sqlc.arg(source_round)::integer::text
  AND t.workspace_id=n.workspace_id AND t.status IN ('queued','deferred','dispatched') AND t.started_at IS NULL
 FOR UPDATE OF t SKIP LOCKED
), reset AS (
 UPDATE seeyon_workflow_node n SET state='waiting',reason='workflow_status_reopened',
  run_id=NULL,dispatched_issue_revision=0,dispatch_epoch=n.dispatch_epoch+1,input_rounds='{}'::jsonb,updated_at=now()
 FROM ready_to_withdraw w
 WHERE n.workspace_id=sqlc.arg(workspace_id) AND n.document_id=sqlc.arg(document_id)
  AND n.node_id=w.node_id AND n.run_id=w.id AND n.state IN ('ready','running')
  AND n.input_rounds->>sqlc.arg(source_node_id)::text=sqlc.arg(source_round)::integer::text
 RETURNING w.id
)
UPDATE agent_task_queue t SET status='cancelled',completed_at=now(),prepare_lease_expires_at=NULL,
 cancelled_by_type='system',cancelled_by_id=NULL,cancelled_by_name=NULL
FROM reset WHERE t.id=reset.id RETURNING t.*;
-- name: SeeyonLockWorkflowExecutionsForParentIssue :many
SELECT e.* FROM seeyon_workflow_execution e JOIN seeyon_workflow_document d ON d.workspace_id=e.workspace_id AND d.id=e.document_id WHERE d.workspace_id=$1 AND d.issue_id=$2 ORDER BY e.document_id FOR UPDATE OF e;
-- name: SeeyonDetachWorkflowParentIssue :exec
UPDATE seeyon_workflow_document SET issue_id=NULL WHERE workspace_id=$1 AND issue_id=$2;

-- name: SeeyonBumpWorkflowExecutionVersion :exec
UPDATE seeyon_workflow_execution SET version=version+1,updated_at=now() WHERE workspace_id=$1 AND document_id=$2;
-- name: SeeyonWorkflowNodeAcceptancePending :one
SELECT EXISTS(SELECT 1 FROM seeyon_workflow_operation WHERE workspace_id=$1 AND document_id=$2 AND node_id=$3 AND round=$4 AND dispatch_epoch=$5 AND kind='accept' AND state IN ('pending','working','failed'))::boolean;
-- name: SeeyonSetWorkflowNodeOperationReason :exec
UPDATE seeyon_workflow_node SET reason=$6,updated_at=now() WHERE workspace_id=$1 AND document_id=$2 AND node_id=$3 AND round=$4 AND dispatch_epoch=$5 AND state NOT IN ('accepted','retired','released');
-- name: SeeyonWorkflowTaskContextEnabled :one
WITH RECURSIVE ancestors AS (
 SELECT i.id,i.parent_issue_id,ARRAY[i.id] AS path FROM issue i WHERE i.workspace_id=sqlc.arg(workspace_id) AND i.id=sqlc.narg(issue_id)::uuid
 UNION ALL SELECT p.id,p.parent_issue_id,a.path||p.id FROM issue p JOIN ancestors a ON p.id=a.parent_issue_id WHERE p.workspace_id=sqlc.arg(workspace_id) AND NOT p.id=ANY(a.path)
)
SELECT (COALESCE((SELECT c.enabled FROM seeyon_workflow_config c WHERE c.workspace_id=sqlc.arg(workspace_id)),false) OR EXISTS(SELECT 1 FROM seeyon_workflow_execution e JOIN seeyon_workflow_document d ON d.workspace_id=e.workspace_id AND d.id=e.document_id WHERE e.workspace_id=sqlc.arg(workspace_id) AND d.deleted_at IS NULL AND (d.chat_session_id=sqlc.narg(chat_session_id)::uuid OR d.issue_id IN (SELECT a.id FROM ancestors a))))::boolean;
-- name: SeeyonWorkflowIssueDeletionRelevant :one
WITH RECURSIVE ancestors AS (
 SELECT i.id,i.parent_issue_id,ARRAY[i.id] AS path FROM issue i WHERE i.workspace_id=sqlc.arg(workspace_id) AND i.id=ANY(sqlc.arg(issue_ids)::uuid[]) AND EXISTS(SELECT 1 FROM seeyon_workflow_node n WHERE n.workspace_id=sqlc.arg(workspace_id))
 UNION ALL SELECT p.id,p.parent_issue_id,a.path||p.id FROM issue p JOIN ancestors a ON p.id=a.parent_issue_id WHERE p.workspace_id=sqlc.arg(workspace_id) AND NOT p.id=ANY(a.path)
)
SELECT (EXISTS(SELECT 1 FROM seeyon_workflow_node n JOIN ancestors a ON a.id=n.issue_id WHERE n.workspace_id=sqlc.arg(workspace_id))
 OR EXISTS(SELECT 1 FROM agent_task_queue t JOIN seeyon_workflow_run r ON r.task_id=t.id WHERE t.workspace_id=sqlc.arg(workspace_id) AND t.issue_id=ANY(sqlc.arg(issue_ids)::uuid[]))
 OR EXISTS(SELECT 1 FROM agent_task_queue t JOIN seeyon_workflow_task_snapshot s ON s.task_id=t.id WHERE t.workspace_id=sqlc.arg(workspace_id) AND t.issue_id=ANY(sqlc.arg(issue_ids)::uuid[]))
 OR EXISTS(SELECT 1 FROM seeyon_workflow_document d WHERE d.workspace_id=sqlc.arg(workspace_id) AND (d.issue_id=ANY(sqlc.arg(issue_ids)::uuid[])
 OR EXISTS(SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(d.graph->'nodes')='array' THEN d.graph->'nodes' ELSE '[]'::jsonb END) AS linked(node) JOIN unnest(sqlc.arg(issue_ids)::uuid[]) AS deleting(id) ON linked.node->>'issue_id'=deleting.id::text)
 OR EXISTS(SELECT 1 FROM seeyon_workflow_revision r CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(r.graph->'nodes')='array' THEN r.graph->'nodes' ELSE '[]'::jsonb END) AS linked(node) JOIN unnest(sqlc.arg(issue_ids)::uuid[]) AS deleting(id) ON linked.node->>'issue_id'=deleting.id::text WHERE r.document_id=d.id AND r.revision=d.active_revision))))::boolean;
-- name: SeeyonLockWorkflowExecutionNode :one
SELECT * FROM seeyon_workflow_node WHERE workspace_id=$1 AND document_id=$2 AND node_id=$3 FOR UPDATE;
-- name: SeeyonLockWorkflowIssueForReferenceWrite :one
SELECT id FROM issue WHERE workspace_id=$1 AND id=$2 FOR KEY SHARE NOWAIT;

-- name: SeeyonWorkflowWorkerReviewReply :one
-- Only a member's direct follow-up to a completed delivery may request a second look.
SELECT n.node_id, n.issue_id
FROM seeyon_workflow_run r
JOIN seeyon_workflow_node n ON n.workspace_id=r.workspace_id AND n.document_id=r.document_id AND n.node_id=r.node_id
 AND n.round=r.round AND n.dispatch_epoch=r.dispatch_epoch
JOIN agent_task_queue t ON t.id=r.task_id AND t.workspace_id=n.workspace_id AND t.issue_id=n.issue_id
JOIN agent_task_queue delivered ON delivered.id=n.run_id AND delivered.agent_id=t.agent_id
JOIN comment c ON c.id=t.trigger_comment_id AND c.issue_id=n.issue_id AND c.workspace_id=n.workspace_id
JOIN issue i ON i.id=n.issue_id AND i.workspace_id=n.workspace_id
JOIN seeyon_workflow_document d ON d.id=n.document_id AND d.workspace_id=n.workspace_id
WHERE r.workspace_id=$1 AND r.document_id=$2 AND r.task_id=$3 AND NOT r.supplemental
 AND n.state IN ('running','review') AND t.status IN ('running','dispatched')
 AND t.rerun_of_task_id IS NULL AND t.retry_of_task_id IS NULL AND t.delegated_from_task_id IS NULL
 AND c.author_type='member' AND c.deleted_at IS NULL AND c.revision=1 AND c.updated_at=c.created_at
 AND i.revision=r.member_reply_issue_revision+(
   SELECT count(*) FROM comment ack WHERE ack.workspace_id=n.workspace_id AND ack.issue_id=n.issue_id AND ack.parent_id=c.id
     AND ack.source_task_id=t.id AND ack.author_type='agent' AND ack.author_id=t.agent_id
     AND ack.deleted_at IS NULL AND ack.revision=1)
 AND delivered.status='completed' AND delivered.completed_at<=t.created_at
 AND NOT EXISTS (SELECT 1 FROM comment later WHERE later.issue_id=d.issue_id AND later.workspace_id=n.workspace_id
   AND later.author_type='member' AND later.deleted_at IS NULL AND later.updated_at>c.created_at)
 AND NOT EXISTS (SELECT 1 FROM attachment a WHERE a.issue_id=n.issue_id AND a.workspace_id=n.workspace_id AND a.created_at>c.created_at);

-- name: SeeyonMarkWorkflowApprovalReply :execrows
UPDATE seeyon_workflow_run SET supplemental=true
WHERE workspace_id=$1 AND document_id=$2 AND task_id=$3 AND node_id=$4 AND round=$5 AND dispatch_epoch=$6 AND NOT supplemental;

-- name: SeeyonSupersedeUnsentWorkflowStarts :exec
-- The source will advance a round. Rebuild an unsent start from fresh inputs
-- without withdrawing an already promoted Issue or a bound, live delivery.
UPDATE seeyon_workflow_operation o SET state='superseded', updated_at=now()
FROM seeyon_workflow_node n
WHERE o.workspace_id=$1 AND o.document_id=$2 AND o.kind='start'
  AND n.workspace_id=o.workspace_id AND n.document_id=o.document_id AND n.node_id=o.node_id
  AND n.round=o.round AND n.dispatch_epoch=o.dispatch_epoch
  AND n.state IN ('waiting','ready') AND n.run_id IS NULL AND n.dispatched_issue_revision=0
  AND (o.state IN ('pending','failed','abandoned') OR (o.state='working' AND o.lease_until<now()))
  AND jsonb_exists_any(o.payload->'input_rounds', sqlc.arg(source_ids)::text[]);

-- name: SeeyonIssueUsesOrchestration :one
-- Only a bound node or a coordinating parent owns its status transitions.
SELECT EXISTS (
    SELECT 1 FROM seeyon_workflow_node n
    WHERE n.workspace_id = sqlc.arg(workspace_id) AND n.issue_id = sqlc.arg(issue_id)
      AND n.state NOT IN ('retired', 'released')
    UNION ALL
    SELECT 1 FROM seeyon_workflow_document d
    JOIN seeyon_workflow_execution e ON e.workspace_id = d.workspace_id AND e.document_id = d.id
    WHERE d.workspace_id = sqlc.arg(workspace_id) AND d.issue_id = sqlc.arg(issue_id)
      AND d.kind = 'reference' AND d.deleted_at IS NULL
)::boolean;
