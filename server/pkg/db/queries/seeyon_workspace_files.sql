-- name: SeeyonWorkspaceFileCreate :one
WITH target AS MATERIALIZED (
 SELECT id FROM workspace WHERE id=sqlc.arg(workspace_id)::text::uuid FOR KEY SHARE
)
INSERT INTO seeyon_workspace_file_operation (id, owner_id, workspace_id, agent_id, runtime_id, daemon_id, status, data, expires_at)
SELECT sqlc.arg(id)::text, sqlc.arg(owner_id)::text, sqlc.arg(workspace_id)::text,
 sqlc.arg(agent_id)::text, sqlc.arg(runtime_id)::text, sqlc.arg(daemon_id)::text,
 'pending', sqlc.arg(data)::jsonb, now() + interval '2 minutes'
FROM target
ON CONFLICT (id) DO UPDATE SET id = seeyon_workspace_file_operation.id
RETURNING *;

-- name: SeeyonWorkspaceFileDeleteWorkspace :exec
DELETE FROM seeyon_workspace_file_operation WHERE workspace_id = $1;

-- name: SeeyonWorkspaceFileGet :one
SELECT * FROM seeyon_workspace_file_operation WHERE id = $1;

-- name: SeeyonWorkspaceFilePending :many
SELECT id FROM seeyon_workspace_file_operation
WHERE runtime_id = $1 AND status IN ('pending', 'running') AND expires_at > now()
ORDER BY created_at LIMIT 4;

-- name: SeeyonWorkspaceFileClaim :one
UPDATE seeyon_workspace_file_operation
SET status = 'running', claim_token = $2, expires_at = clock_timestamp() + interval '15 seconds', updated_at = clock_timestamp()
WHERE id = $1 AND status = 'pending' AND expires_at > now()
RETURNING *;

-- name: SeeyonWorkspaceFileComplete :execrows
UPDATE seeyon_workspace_file_operation SET status = $3, data = $4, updated_at = now()
WHERE id = $1 AND claim_token = $2 AND status = 'running';

-- name: SeeyonWorkspaceFileCleanup :exec
DELETE FROM seeyon_workspace_file_operation WHERE id IN (
 SELECT old.id FROM seeyon_workspace_file_operation old WHERE old.created_at < now() - interval '24 hours'
 AND (old.memory_captured_at IS NULL
 OR NOT EXISTS (SELECT 1 FROM agent a WHERE a.id::text=old.agent_id AND a.workspace_id::text=old.workspace_id AND a.owner_id::text=old.owner_id)
 OR (EXISTS (
  SELECT 1 FROM seeyon_workspace_file_operation newer WHERE newer.agent_id=old.agent_id AND newer.workspace_id=old.workspace_id AND newer.owner_id=old.owner_id
  AND newer.memory_captured_at IS NOT NULL
  AND (newer.memory_captured_at, newer.id) > (old.memory_captured_at, old.id)
 ) AND (old.status <> 'completed' OR EXISTS (
  SELECT 1 FROM seeyon_workspace_file_operation newer WHERE newer.agent_id=old.agent_id AND newer.workspace_id=old.workspace_id AND newer.owner_id=old.owner_id
  AND newer.status='completed' AND newer.memory_captured_at IS NOT NULL
  AND (newer.memory_captured_at, newer.id) > (old.memory_captured_at, old.id)
 ))))
 ORDER BY old.created_at LIMIT 100
);

-- name: SeeyonMemorySyncLatest :one
SELECT id, owner_id, workspace_id, agent_id, runtime_id, daemon_id, status,
 (data-'memory_bundle')::jsonb AS data,
 claim_token, expires_at, created_at, updated_at, memory_captured_at
FROM seeyon_workspace_file_operation
WHERE agent_id=sqlc.arg(agent_id)::text AND workspace_id=sqlc.arg(workspace_id)::text AND owner_id=sqlc.arg(owner_id)::text
AND memory_captured_at IS NOT NULL
ORDER BY memory_captured_at DESC, id DESC LIMIT 1;

-- name: SeeyonMemorySyncLatestCompleted :one
SELECT id, owner_id, workspace_id, agent_id, runtime_id, daemon_id, status,
 CASE WHEN sqlc.arg(include_entries)::boolean THEN data ELSE data-'memory_bundle' END::jsonb AS data,
 claim_token, expires_at, created_at, updated_at, memory_captured_at
FROM seeyon_workspace_file_operation
WHERE agent_id=sqlc.arg(agent_id)::text AND workspace_id=sqlc.arg(workspace_id)::text AND owner_id=sqlc.arg(owner_id)::text
AND memory_captured_at IS NOT NULL AND status='completed'
ORDER BY memory_captured_at DESC, id DESC LIMIT 1;

-- name: SeeyonMemorySyncCapture :one
SELECT clock_timestamp()::timestamptz;

-- name: SeeyonMemorySyncFingerprints :many
SELECT id::text, checksum FROM seeyon_agent_memory
WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid AND NOT deleted
 AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (
      COALESCE(NULLIF(data->>'project_id','')::uuid,'00000000-0000-0000-0000-000000000000'::uuid)
      = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
 AND (data->>'status'='active' OR (scope='agent' AND data->>'status'='searchable'
      AND data->>'source_type' IN ('upload','auto_extracted') AND data->>'kind'='experience' AND data->>'load_mode'='on_demand'))
 AND ((scope='agent' AND scope_id=sqlc.arg(agent_id)::text::uuid AND data->>'updated_by'=sqlc.arg(owner_id)::text)
 OR (scope='listing' AND scope_id::text=sqlc.arg(listing_id)::text AND data->>'source_type' IS DISTINCT FROM 'upload'))
 AND NOT (scope='agent' AND coalesce(data->>'source_type','')='auto_extracted'
          AND coalesce(data->>'project_id','')='' AND coalesce(data->>'source_basis','')<>'named_test'
          AND coalesce(data->>'content','') ~ sqlc.arg(relative_project)::text)
ORDER BY id;
