-- name: SeeyonWorkflowEvidenceAttachments :many
SELECT a.id, a.filename
FROM attachment a
LEFT JOIN comment c ON c.id = a.comment_id
WHERE a.workspace_id = sqlc.arg(workspace_id)
  AND (a.issue_id = sqlc.arg(issue_id)::uuid OR c.issue_id = sqlc.arg(issue_id)::uuid)
  AND a.id = ANY(sqlc.arg(ids)::uuid[]);

-- name: SeeyonWorkflowEvidenceMergeRequests :many
SELECT p.html_url, p.head_sha
FROM issue_vcs_pull_request l JOIN vcs_pull_request p ON p.id = l.pull_request_id
WHERE l.issue_id = sqlc.arg(issue_id)::uuid AND p.workspace_id = sqlc.arg(workspace_id)
  AND p.html_url = ANY(sqlc.arg(urls)::text[])
UNION
SELECT p.html_url, p.head_sha
FROM issue_pull_request l JOIN github_pull_request p ON p.id = l.pull_request_id
WHERE l.issue_id = sqlc.arg(issue_id)::uuid AND p.workspace_id = sqlc.arg(workspace_id)
  AND p.html_url = ANY(sqlc.arg(urls)::text[]);

-- name: SeeyonRecordManualAcceptanceEvidence :exec
INSERT INTO seeyon_workflow_operation(workspace_id,document_id,operation_key,node_id,round,kind,state,dispatch_epoch,payload,plan_hash)
VALUES ($1,$2,$3,$4,$5,'accept_evidence','completed',$6,sqlc.arg(payload)::jsonb || jsonb_strip_nulls(jsonb_build_object(
    'actor_type', NULLIF(current_setting('multica.actor_type',true),''),
    'actor_id', NULLIF(current_setting('multica.actor_id',true),''),
    'source_task_id', NULLIF(current_setting('multica.source_task_id',true),''))),sqlc.arg(plan_hash))
ON CONFLICT (workspace_id,document_id,operation_key) DO NOTHING;

-- name: SeeyonCurrentAcceptanceEvidence :many
SELECT n.node_id, (o.payload -> 'acceptance_evidence')::jsonb AS evidence
FROM seeyon_workflow_node n JOIN seeyon_workflow_operation o
  ON o.workspace_id=n.workspace_id AND o.document_id=n.document_id AND o.node_id=n.node_id
  AND o.round=n.round AND o.dispatch_epoch=n.dispatch_epoch
WHERE n.workspace_id=$1 AND n.document_id=$2 AND (n.state='accepted' OR (n.state='released' AND n.accepted_issue_revision > 0))
  AND o.state='completed' AND o.kind IN ('accept_evidence','accept') AND o.payload ? 'acceptance_evidence';

-- name: SeeyonRetainedWorkflowInputs :many
-- A consumer can keep an earlier input across rework. Read only the
-- original start and final acceptance for the exact consumed rounds.
WITH wanted AS (
    SELECT unnest(sqlc.arg(node_ids)::text[]) AS node_id, unnest(sqlc.arg(rounds)::int4[]) AS round
)
SELECT DISTINCT ON (o.node_id,o.round,(o.kind='start'))
    o.node_id, o.round, o.kind, COALESCE(o.payload->>'issue_id','')::text AS issue_id,
    COALESCE(o.payload->'input_rounds','{}'::jsonb)::jsonb AS input_rounds,
    COALESCE(o.payload->'acceptance_evidence','null'::jsonb)::jsonb AS evidence
FROM seeyon_workflow_operation o JOIN wanted w ON w.node_id=o.node_id AND w.round=o.round
WHERE o.workspace_id=sqlc.arg(workspace_id) AND o.document_id=sqlc.arg(document_id)
  AND o.state='completed' AND o.kind IN ('start','accept_evidence','accept')
ORDER BY o.node_id,o.round,(o.kind='start'),o.dispatch_epoch DESC,o.created_at DESC,o.operation_key DESC;
