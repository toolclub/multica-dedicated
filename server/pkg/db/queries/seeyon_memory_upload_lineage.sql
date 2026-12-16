-- name: SeeyonUploadNamedSource :one
SELECT source_key FROM seeyon_memory_upload_lineage
WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3 AND (source_key=$4 OR last_filename=$4)
ORDER BY (source_key=$4) DESC LIMIT 1;

-- name: SeeyonUploadSourceTrees :many
SELECT source_key,manifest FROM seeyon_memory_upload_lineage
WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3 AND tree_key=$4 AND head_job<>'';

-- name: SeeyonUploadSource :one
SELECT * FROM seeyon_memory_upload_lineage WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3 AND source_key=$4;

-- name: SeeyonLegacyUploadHead :one
SELECT id,result_ids FROM seeyon_memory_upload WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3 AND filename=$4
 AND archive IS NOT NULL AND status='completed' AND source_key='' ORDER BY created_at DESC,id DESC LIMIT 1;

-- name: SeeyonUploadTrackSource :exec
INSERT INTO seeyon_memory_upload_lineage(workspace_id,owner_id,agent_id,source_key,latest_job,last_filename,head_job,result_ids)
VALUES($1,$2,$3,$4,$5,$6,$7,$8)
ON CONFLICT(workspace_id,owner_id,agent_id,source_key) DO UPDATE SET latest_job=excluded.latest_job,last_filename=excluded.last_filename;

-- name: SeeyonUploadSupersede :exec
UPDATE seeyon_memory_upload SET status='failed',error_code='source_superseded',claim_token='',report_digest='',archive='', content='',updated_at=clock_timestamp()
WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3 AND COALESCE(NULLIF(source_key,''),filename)=$4 AND archive IS NOT NULL
 AND id<>$5 AND status IN ('queued','running','failed') AND error_code NOT IN ('discarded','source_superseded');

-- name: SeeyonUploadAdvanceSource :execrows
UPDATE seeyon_memory_upload_lineage SET head_job=sqlc.arg(job),tree_key=sqlc.arg(tree_key),manifest=sqlc.arg(manifest),result_ids=sqlc.arg(ids),coverage_verified=sqlc.arg(verified),detail_reviewed=sqlc.arg(detailed)
WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3 AND source_key=$4 AND latest_job=sqlc.arg(job);

-- name: SeeyonUploadDeltaCounts :exec
UPDATE seeyon_memory_upload SET delta_counts=$2 WHERE id=$1;

-- name: SeeyonPruneUploadSources :execrows
DELETE FROM seeyon_memory_upload_lineage WHERE (workspace_id,owner_id,agent_id,source_key) IN (
 SELECT l.workspace_id,l.owner_id,l.agent_id,l.source_key FROM seeyon_memory_upload_lineage l
 WHERE NOT EXISTS(SELECT 1 FROM agent a WHERE a.id=l.agent_id::uuid AND a.workspace_id=l.workspace_id::uuid AND a.owner_id=l.owner_id::uuid)
 OR (l.head_job='' AND NOT EXISTS(SELECT 1 FROM seeyon_memory_upload j WHERE j.id=l.latest_job))
 LIMIT 100 FOR UPDATE OF l SKIP LOCKED);

-- name: SeeyonLegacyUploadMemoryIDs :many
-- Private entries outlive their original upload history. An exact filename
-- plus its original owner and Agent can recover their lineage after retention.
SELECT id::text FROM seeyon_agent_memory WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid AND scope='agent'
 AND scope_id=sqlc.arg(agent_id)::text::uuid AND data->>'source_type'='upload' AND data->>'updated_by'=sqlc.arg(owner_id)::text
 AND data->>'source_file'=sqlc.arg(filename)::text ORDER BY id;

-- name: SeeyonUploadJobScope :one
SELECT agent_id, COALESCE(NULLIF(source_key,''),filename)::text AS source_key, (archive IS NOT NULL)::boolean AS is_archive
FROM seeyon_memory_upload WHERE workspace_id=$1 AND owner_id=$2 AND id=$3 AND runtime_id=$4 AND daemon_id=$5;

-- name: SeeyonLatestLegacyArchiveJob :one
SELECT id FROM seeyon_memory_upload WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3
 AND COALESCE(NULLIF(source_key,''),filename)=sqlc.arg(source_key)::text AND archive IS NOT NULL AND error_code NOT IN ('discarded','source_superseded')
ORDER BY created_at DESC,id DESC LIMIT 1;

-- name: SeeyonUploadRecordCoverage :exec
UPDATE seeyon_memory_upload SET coverage_counts=$2 WHERE id=$1;
