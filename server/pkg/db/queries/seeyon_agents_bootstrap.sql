-- name: SeeyonPlazaBootstrapMemberRole :one
SELECT m.role
FROM member m JOIN workspace w ON w.id = m.workspace_id
WHERE m.workspace_id = sqlc.arg(workspace_id)::text::uuid
  AND m.user_id = sqlc.arg(user_id)::text::uuid;

-- name: SeeyonPlazaBootstrapDefault :one
SELECT d.version_id::text AS version_id, v.version, v.source, (d.updated_by IS NOT NULL)::boolean AS explicitly_selected
FROM seeyon_agent_bootstrap_default d
JOIN seeyon_agent_bootstrap_version v ON v.id = d.version_id AND v.workspace_id = d.workspace_id
WHERE d.workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaBootstrapLockWorkspace :one
SELECT id::text FROM workspace
WHERE id = sqlc.arg(workspace_id)::text::uuid FOR UPDATE;

-- name: SeeyonPlazaBootstrapEnsureEmbedded :one
INSERT INTO seeyon_agent_bootstrap_version
  (id, workspace_id, version, package_sha256, content, source, source_commit)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(workspace_id)::text::uuid,
        sqlc.arg(version)::text, sqlc.arg(package_sha256)::text,
        sqlc.arg(content)::bytea, 'embedded', '')
ON CONFLICT (workspace_id, version)
DO UPDATE SET version = seeyon_agent_bootstrap_version.version
RETURNING id::text;

-- name: SeeyonPlazaBootstrapEnsureDefault :one
INSERT INTO seeyon_agent_bootstrap_default (workspace_id, version_id)
VALUES (sqlc.arg(workspace_id)::text::uuid, sqlc.arg(version_id)::text::uuid)
ON CONFLICT (workspace_id)
DO UPDATE SET workspace_id = seeyon_agent_bootstrap_default.workspace_id
RETURNING version_id::text;

-- name: SeeyonPlazaBootstrapPromoteEmbeddedDefault :exec
UPDATE seeyon_agent_bootstrap_default
SET version_id = sqlc.arg(version_id)::text::uuid, updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid AND updated_by IS NULL;

-- name: SeeyonPlazaBootstrapContent :one
SELECT version, package_sha256, content
FROM seeyon_agent_bootstrap_version
WHERE id = sqlc.arg(id)::text::uuid
  AND workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaBootstrapListVersions :many
SELECT id::text, version, package_sha256, source_commit, source,
       created_by, created_at
FROM seeyon_agent_bootstrap_version
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid
ORDER BY created_at DESC, id DESC;

-- name: SeeyonPlazaBootstrapLockWorkspaceReference :one
SELECT id::text FROM workspace
WHERE id = sqlc.arg(workspace_id)::text::uuid FOR KEY SHARE;

-- name: SeeyonPlazaBootstrapLockMemberRole :one
SELECT role FROM member
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid
  AND user_id = sqlc.arg(user_id)::text::uuid FOR SHARE;

-- name: SeeyonPlazaBootstrapInsertVersion :one
INSERT INTO seeyon_agent_bootstrap_version
  (id, workspace_id, version, package_sha256, content, source, source_commit, created_by)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(workspace_id)::text::uuid,
        sqlc.arg(version)::text, sqlc.arg(package_sha256)::text,
        sqlc.arg(content)::bytea, 'uploaded', sqlc.arg(source_commit)::text,
        sqlc.arg(created_by)::text::uuid)
ON CONFLICT (workspace_id, version) DO NOTHING
RETURNING created_at;

-- name: SeeyonPlazaBootstrapFindVersion :one
SELECT id::text, package_sha256, created_at, content, source,
       created_by, source_commit
FROM seeyon_agent_bootstrap_version
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid
  AND version = sqlc.arg(version)::text;

-- name: SeeyonPlazaBootstrapRecordPublish :exec
INSERT INTO seeyon_agent_bootstrap_event
  (id, workspace_id, version_id, action, actor_id)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(workspace_id)::text::uuid,
        sqlc.arg(version_id)::text::uuid, 'publish', sqlc.arg(actor_id)::text::uuid);

-- name: SeeyonPlazaBootstrapVersionMetadata :one
SELECT version, package_sha256, source_commit, source, created_by, created_at
FROM seeyon_agent_bootstrap_version
WHERE id = sqlc.arg(id)::text::uuid
  AND workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaBootstrapLockDefault :one
SELECT version_id::text FROM seeyon_agent_bootstrap_default
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid FOR UPDATE;

-- name: SeeyonPlazaBootstrapUpdateDefault :exec
UPDATE seeyon_agent_bootstrap_default
SET version_id = sqlc.arg(version_id)::text::uuid,
    updated_by = sqlc.arg(updated_by)::text::uuid, updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaBootstrapRecordActivation :exec
INSERT INTO seeyon_agent_bootstrap_event
  (id, workspace_id, version_id, previous_version_id, action, actor_id)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(workspace_id)::text::uuid,
        sqlc.arg(version_id)::text::uuid, sqlc.arg(previous_version_id)::text::uuid,
        'activate', sqlc.arg(actor_id)::text::uuid);

-- name: SeeyonPlazaBootstrapListEvents :many
SELECT id::text, action, version_id::text, previous_version_id,
       actor_id::text, created_at
FROM seeyon_agent_bootstrap_event
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid
ORDER BY created_at DESC, id DESC LIMIT 100;

-- name: SeeyonPlazaBootstrapLegacyPin :one
SELECT version_id::text FROM seeyon_agent_bootstrap_legacy_pin
WHERE operation_id = sqlc.arg(operation_id)::text::uuid
  AND workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaBootstrapListUnpinnedOperations :many
SELECT id::text, workspace_id::text FROM seeyon_agent_operation
WHERE COALESCE(data->>'bootstrap_version_id', '') = ''
  AND NOT EXISTS (SELECT 1 FROM seeyon_agent_bootstrap_legacy_pin p WHERE p.operation_id = seeyon_agent_operation.id);

-- name: SeeyonPlazaBootstrapOldestEmbedded :one
SELECT id::text, version FROM seeyon_agent_bootstrap_version
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid AND source = 'embedded'
ORDER BY created_at LIMIT 1;

-- name: SeeyonPlazaBootstrapInsertLegacyPin :exec
INSERT INTO seeyon_agent_bootstrap_legacy_pin (operation_id, workspace_id, version_id)
VALUES (sqlc.arg(operation_id)::text::uuid, sqlc.arg(workspace_id)::text::uuid,
        sqlc.arg(version_id)::text::uuid)
ON CONFLICT (operation_id) DO NOTHING;

-- name: SeeyonPlazaBootstrapDeleteWorkspacePins :exec
DELETE FROM seeyon_agent_bootstrap_legacy_pin
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaBootstrapDeleteWorkspaceEvents :exec
DELETE FROM seeyon_agent_bootstrap_event
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaBootstrapDeleteWorkspaceDefault :exec
DELETE FROM seeyon_agent_bootstrap_default
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaBootstrapDeleteWorkspaceVersions :exec
DELETE FROM seeyon_agent_bootstrap_version
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaBootstrapWorkerOperation :one
SELECT id::text FROM seeyon_agent_operation
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid
  AND owner_id = sqlc.arg(owner_id)::text::uuid
  AND data->>'task_id' = sqlc.arg(task_id)::text
  AND data->>'bootstrap_version_id' = sqlc.arg(version_id)::text
LIMIT 1;
