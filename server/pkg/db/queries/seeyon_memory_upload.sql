-- name: SeeyonUploadTarget :one
SELECT runtime_id,coalesce(daemon_id,'')::text AS daemon_id,route::text,model FROM seeyon_memory_upload_target
WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3 AND (NOT sqlc.arg(require_archive)::boolean OR archive_supported);

-- name: SeeyonUploadSupportsDetailReview :one
SELECT EXISTS (
 SELECT 1 FROM seeyon_memory_upload_target t JOIN agent_runtime r ON r.id=t.runtime_id::uuid
 WHERE t.workspace_id=$1 AND t.owner_id=$2 AND t.agent_id=$3 AND t.archive_supported
 AND r.metadata->'capabilities' ? 'seeyon-upload-detail-review-v1'
)::boolean;

-- name: SeeyonUploadRequest :many
SELECT sqlc.embed(i),j.fingerprint FROM seeyon_memory_upload_info i JOIN seeyon_memory_upload j USING(id)
WHERE i.workspace_id=$1 AND i.owner_id=$2 AND i.agent_id=$3 AND i.request_id IN (
 SELECT sqlc.arg(request_id)::text UNION ALL
 SELECT a.canonical_request FROM seeyon_memory_upload_alias a
 WHERE a.workspace_id=$1 AND a.owner_id=$2 AND a.agent_id=$3 AND a.request_id=sqlc.arg(request_id)
) ORDER BY i.path;

-- name: SeeyonUploadByFingerprint :one
SELECT u.request_id, (u.archive IS NOT NULL AND u.status='completed' AND (u.coverage_counts IS NULL OR
 (sqlc.arg(detail_requested)::boolean AND NOT EXISTS (
 SELECT 1 FROM seeyon_memory_upload_lineage l WHERE l.workspace_id=u.workspace_id AND l.owner_id=u.owner_id
 AND l.agent_id=u.agent_id AND l.source_key=sqlc.arg(source_key)::text AND l.head_job=u.id AND l.detail_reviewed)))) AS needs_review FROM seeyon_memory_upload u
WHERE u.workspace_id=$1 AND u.owner_id=$2 AND u.agent_id=$3 AND u.fingerprint=$4
 AND u.error_code NOT IN ('discarded','source_superseded')
 AND (u.archive IS NULL OR u.id=coalesce(
  (SELECT l.latest_job FROM seeyon_memory_upload_lineage l WHERE l.workspace_id=u.workspace_id AND l.owner_id=u.owner_id
   AND l.agent_id=u.agent_id AND l.source_key=sqlc.arg(source_key)::text),
  (SELECT j.id FROM seeyon_memory_upload j WHERE j.workspace_id=u.workspace_id AND j.owner_id=u.owner_id AND j.agent_id=u.agent_id
   AND j.filename=sqlc.arg(source_key)::text AND j.archive IS NOT NULL ORDER BY j.created_at DESC,j.id DESC LIMIT 1)))
ORDER BY u.created_at DESC,u.id DESC LIMIT 1 FOR SHARE OF u;

-- name: SeeyonUploadAlias :exec
-- An explicit re-selection brings its retained results back into recent history.
WITH touched AS (
 UPDATE seeyon_memory_upload j SET updated_at=clock_timestamp()
 WHERE j.workspace_id=sqlc.arg(workspace_id) AND j.owner_id=sqlc.arg(owner_id) AND j.agent_id=sqlc.arg(agent_id)
 AND j.request_id=sqlc.arg(canonical_request) AND j.error_code<>'discarded'
)
INSERT INTO seeyon_memory_upload_alias(workspace_id,owner_id,agent_id,request_id,canonical_request)
VALUES (sqlc.arg(workspace_id),sqlc.arg(owner_id),sqlc.arg(agent_id),sqlc.arg(request_id),sqlc.arg(canonical_request))
ON CONFLICT (workspace_id,owner_id,agent_id,request_id) DO UPDATE SET canonical_request=excluded.canonical_request;

-- name: SeeyonUploadOpenCount :one
SELECT count(DISTINCT (agent_id,request_id)) FROM seeyon_memory_upload
WHERE workspace_id=$1 AND owner_id=$2 AND status<>'completed' AND error_code NOT IN ('discarded','source_superseded');

-- name: SeeyonUploadEnqueue :exec
INSERT INTO seeyon_memory_upload(id,workspace_id,owner_id,agent_id,request_id,fingerprint,filename,path,content,runtime_id,daemon_id,route,model,archive,source_key,detail_requested)
VALUES (sqlc.arg(id),sqlc.arg(workspace_id),sqlc.arg(owner_id),sqlc.arg(agent_id),
 sqlc.arg(request_id),sqlc.arg(fingerprint),sqlc.arg(filename),sqlc.arg(filename),sqlc.arg(content),
 sqlc.arg(runtime_id),sqlc.arg(daemon_id),sqlc.arg(route),sqlc.arg(model),NULLIF(sqlc.arg(archive)::bytea,''::bytea),sqlc.arg(source_key),sqlc.arg(detail_requested));

-- name: SeeyonUploadList :many
WITH recent AS (
 SELECT j.request_id FROM seeyon_memory_upload j WHERE j.workspace_id=$1 AND j.owner_id=$2 AND j.agent_id=$3 AND j.error_code<>'discarded'
 GROUP BY j.request_id ORDER BY max(j.updated_at) DESC,j.request_id LIMIT 50
), active AS (
 SELECT j.request_id FROM seeyon_memory_upload j WHERE j.workspace_id=$1 AND j.owner_id=$2 AND j.agent_id=$3 AND j.status<>'completed' AND j.error_code NOT IN ('discarded','source_superseded')
)
SELECT sqlc.embed(i) FROM seeyon_memory_upload_info i WHERE i.workspace_id=$1 AND i.owner_id=$2 AND i.agent_id=$3
 AND i.error_code<>'discarded' AND i.request_id IN (SELECT request_id FROM recent UNION SELECT request_id FROM active)
ORDER BY max(i.updated_at) OVER (PARTITION BY i.request_id) DESC,i.request_id,i.path;

-- name: SeeyonUploadRetry :one
UPDATE seeyon_memory_upload j SET status='queued',claim_token='',report_digest='',error_code='',attempts=0,available_at=now(),updated_at=now(),
 runtime_id=t.runtime_id,daemon_id=t.daemon_id,model=t.model,route=t.route FROM seeyon_memory_upload_target t
WHERE t.workspace_id=j.workspace_id AND t.agent_id=j.agent_id AND t.owner_id=j.owner_id AND j.workspace_id=$1 AND j.owner_id=$2 AND j.agent_id=$3 AND j.id=$4 AND (j.archive IS NULL OR t.archive_supported) AND j.error_code NOT IN ('discarded','source_superseded')
 AND (sqlc.narg(expected_update)::timestamptz IS NULL OR j.updated_at=sqlc.narg(expected_update))
 AND (j.status='failed' OR (j.status='queued' AND (j.runtime_id='' OR j.runtime_id<>t.runtime_id OR j.daemon_id<>t.daemon_id OR j.route<>t.route OR j.model<>t.model)))
RETURNING j.id;

-- name: SeeyonUploadInfo :one
SELECT * FROM seeyon_memory_upload_info WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3 AND id=$4;

-- name: SeeyonUploadPending :many
SELECT j.id FROM seeyon_memory_upload j JOIN seeyon_memory_upload_target t USING(workspace_id,owner_id,agent_id)
WHERE j.workspace_id=$1 AND j.owner_id=$2 AND t.runtime_id=$3 AND (sqlc.arg(daemon)::text='' OR t.daemon_id=sqlc.arg(daemon))
 AND j.runtime_id=t.runtime_id AND j.daemon_id=t.daemon_id AND j.route=t.route AND j.model=t.model
 AND (j.archive IS NULL OR (t.archive_supported AND sqlc.arg(allow_archive)::boolean))
 AND j.status IN ('queued','running') AND j.available_at<=now()
ORDER BY j.available_at,j.id LIMIT 3;

-- name: SeeyonUploadLock :one
SELECT sqlc.embed(j),t.route::text AS target_route,t.model::text AS target_model FROM seeyon_memory_upload j JOIN seeyon_memory_upload_target t USING(workspace_id,owner_id,agent_id)
WHERE j.workspace_id=$1 AND j.owner_id=$2 AND t.runtime_id=$3 AND t.daemon_id=$4 AND j.id=$5
 AND j.runtime_id=t.runtime_id AND j.daemon_id=t.daemon_id AND j.route=t.route AND j.model=t.model
 AND (j.archive IS NULL OR (t.archive_supported AND sqlc.arg(allow_archive)::boolean))
FOR UPDATE OF j FOR SHARE OF t;

-- name: SeeyonUploadLease :one
UPDATE seeyon_memory_upload SET status='running',runtime_id=$3,daemon_id=$4,route=$5,model=$6,attempts=attempts+1,claim_token=$2,report_digest='',error_code='',updated_at=now(),detail_requested=sqlc.arg(detail_requested),
 available_at=clock_timestamp()+(sqlc.arg(lease_seconds)::integer * interval '1 second') WHERE id=$1 RETURNING available_at;

-- name: SeeyonUploadFinish :exec
UPDATE seeyon_memory_upload SET status=sqlc.arg(status),error_code=sqlc.arg(error_code),report_digest=sqlc.arg(report_digest),
 result_ids=sqlc.arg(ids)::text[],updated_at=now(),attempts=greatest(0,attempts-sqlc.arg(preemption)::int),
 available_at=clock_timestamp()+(greatest(5*attempts,sqlc.arg(retry_after_seconds)::int) * interval '1 second'),content=CASE WHEN sqlc.arg(status)='completed' THEN '' ELSE content END,
 archive=CASE WHEN sqlc.arg(status)='completed' AND archive IS NOT NULL THEN ''::bytea ELSE archive END WHERE id=$1;

-- name: SeeyonUploadForgetWorkspace :exec
WITH aliases AS (DELETE FROM seeyon_memory_upload_alias a WHERE a.workspace_id=$1), sources AS (DELETE FROM seeyon_memory_upload_lineage WHERE workspace_id=$1)
DELETE FROM seeyon_memory_upload j WHERE j.workspace_id=$1;

-- name: SeeyonPruneUploadAliases :execrows
DELETE FROM seeyon_memory_upload_alias g WHERE (g.workspace_id,g.owner_id,g.agent_id,g.request_id) IN (
 SELECT a.workspace_id,a.owner_id,a.agent_id,a.request_id FROM seeyon_memory_upload_alias a
 WHERE NOT EXISTS(SELECT 1 FROM seeyon_memory_upload j WHERE j.workspace_id=a.workspace_id
 AND j.owner_id=a.owner_id AND j.agent_id=a.agent_id AND j.request_id=a.canonical_request)
 LIMIT 100 FOR UPDATE OF a SKIP LOCKED);

-- name: SeeyonPruneUploads :execrows
DELETE FROM seeyon_memory_upload WHERE id IN (
 SELECT j.id FROM seeyon_memory_upload j WHERE (j.status IN ('completed','failed') AND j.updated_at<now()-interval '30 days')
 OR NOT EXISTS(SELECT 1 FROM agent a WHERE a.id=j.agent_id::uuid AND a.workspace_id=j.workspace_id::uuid AND a.owner_id=j.owner_id::uuid)
 ORDER BY j.updated_at LIMIT 100 FOR UPDATE OF j SKIP LOCKED);

-- name: SeeyonFailUnroutableUploads :execrows
UPDATE seeyon_memory_upload SET status='failed',error_code='runtime_changed',claim_token='',report_digest='',updated_at=now() WHERE id IN (
 SELECT j.id FROM seeyon_memory_upload j LEFT JOIN seeyon_memory_upload_target t USING(workspace_id,owner_id,agent_id)
 WHERE j.runtime_id<>'' AND j.status IN ('queued','running') AND (t.agent_id IS NULL OR (j.archive IS NOT NULL AND NOT t.archive_supported) OR j.runtime_id<>t.runtime_id OR j.daemon_id<>t.daemon_id OR j.route<>t.route OR j.model<>t.model) LIMIT 100 FOR UPDATE OF j SKIP LOCKED);

-- name: SeeyonUploadGuard :one
SELECT a.id FROM workspace w JOIN agent a ON a.workspace_id=w.id
 JOIN member m ON m.workspace_id=w.id AND m.user_id=a.owner_id
 WHERE w.id=sqlc.arg(workspace_id)::text::uuid AND a.id=sqlc.arg(agent_id)::text::uuid AND a.owner_id=sqlc.arg(owner_id)::text::uuid
 AND a.archived_at IS NULL AND a.kind='user' FOR KEY SHARE OF w FOR SHARE OF a,m;

-- name: SeeyonRecoverUploadLeases :execrows
UPDATE seeyon_memory_upload SET status=CASE WHEN attempts>=3 THEN 'failed' ELSE 'queued' END,
 error_code=CASE WHEN attempts>=3 THEN 'lease_expired' ELSE '' END,claim_token='',report_digest='',updated_at=now() WHERE id IN (
 SELECT j.id FROM seeyon_memory_upload j WHERE j.status='running' AND j.available_at<=now()
 ORDER BY j.available_at,j.id LIMIT 100 FOR UPDATE OF j SKIP LOCKED);

-- name: SeeyonDiscardUpload :execrows
-- Keep the request fingerprint until normal terminal retention so a lost
-- acknowledgement cannot resurrect discarded text on a replayed multipart POST.
UPDATE seeyon_memory_upload SET status='failed',error_code='discarded',content='',archive=NULL,filename='',path='',claim_token='',report_digest='',updated_at=now()
WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3 AND id=$4 AND status IN ('queued','failed')
 AND error_code<>'discarded' AND cardinality(result_ids)=0;
