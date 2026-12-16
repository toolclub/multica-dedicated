-- name: SeeyonPlazaStoreCreateOperation :one
INSERT INTO seeyon_agent_operation (id, owner_id, workspace_id, request_key, kind, state, data)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(owner_id)::text::uuid, sqlc.arg(workspace_id)::text::uuid,
        sqlc.arg(request_key)::text, sqlc.arg(kind)::text, sqlc.arg(state)::text, sqlc.arg(data)::jsonb)
ON CONFLICT (owner_id, request_key) DO UPDATE SET request_key = seeyon_agent_operation.request_key
RETURNING id::text, state, data, created_at, updated_at;

-- name: SeeyonPlazaStoreGetOperation :one
SELECT data, state, created_at, updated_at FROM seeyon_agent_operation WHERE id = sqlc.arg(id)::text::uuid;

-- name: SeeyonPlazaStoreUpdateOperation :execrows
UPDATE seeyon_agent_operation SET state = sqlc.arg(state)::text,
-- A stale payload request or heartbeat cannot thaw an installation snapshot.
data = CASE WHEN NULLIF(data#>'{context,memory_bundle}','null'::jsonb) IS NOT NULL
 THEN jsonb_set(sqlc.arg(data)::jsonb,'{context,memory_bundle}',data#>'{context,memory_bundle}')
 ELSE sqlc.arg(data)::jsonb END,
updated_at = now(),
 secret_ciphertext = CASE WHEN sqlc.arg(state)::text IN ('failed','cancelled','installed','completed','published') THEN NULL ELSE secret_ciphertext END,
 secret_expires_at = CASE WHEN sqlc.arg(state)::text IN ('failed','cancelled','installed','completed','published') THEN NULL ELSE secret_expires_at END
WHERE id = sqlc.arg(id)::text::uuid AND state = ANY(sqlc.arg(allowed_states)::text[])
 AND COALESCE((data->>'attempt')::integer,0) = sqlc.arg(expected_attempt)::bigint
 AND (sqlc.arg(retry_transition)::boolean OR COALESCE(data->>'task_id','') = '' OR data->>'task_id' = sqlc.arg(task_id)::text)
 AND (sqlc.arg(retry_transition)::boolean OR COALESCE(data->>'session_id','') = '' OR data->>'session_id' = sqlc.arg(session_id)::text);

-- name: SeeyonPlazaStoreListListings :many
SELECT l.id::text, l.owner_id::text, l.author, l.name, l.description, l.role, l.product_line,
 r.id::text AS release_id, r.version, r.package_sha256, r.requirements, r.file_count, l.created_at, l.updated_at
FROM seeyon_agent_listing l JOIN seeyon_agent_release r ON r.id = l.latest_release_id
WHERE l.source_workspace_id = sqlc.arg(workspace_id)::text::uuid AND l.withdrawn_at IS NULL
 AND (sqlc.arg(search)::text = '' OR l.name ILIKE '%' || sqlc.arg(search)::text || '%' OR l.description ILIKE '%' || sqlc.arg(search)::text || '%' OR l.author ILIKE '%' || sqlc.arg(search)::text || '%')
 AND (sqlc.arg(role)::text = '' OR lower(CASE WHEN l.role IN ('', 'general', 'architecture', 'frontend', 'backend') THEN 'development' ELSE l.role END) = lower(sqlc.arg(role)::text))
 AND (sqlc.arg(author)::text = '' OR l.owner_id::text = sqlc.arg(author)::text)
 AND (sqlc.arg(cursor_time)::text = '' OR (l.updated_at,l.id) < (NULLIF(sqlc.arg(cursor_time)::text,'')::timestamptz,NULLIF(sqlc.arg(cursor_id)::text,'')::uuid))
 AND (NOT sqlc.arg(mine)::boolean OR l.owner_id::text = sqlc.arg(owner_id)::text)
ORDER BY l.updated_at DESC, l.id DESC LIMIT 51;

-- name: SeeyonPlazaStoreListCustomRoles :many
SELECT min(l.role)::text AS role
FROM seeyon_agent_listing l JOIN seeyon_agent_release r ON r.id = l.latest_release_id
WHERE l.source_workspace_id = sqlc.arg(workspace_id)::text::uuid
 AND l.withdrawn_at IS NULL AND l.role LIKE 'tag:%'
GROUP BY lower(l.role)
ORDER BY lower(l.role);

-- name: SeeyonPlazaStoreUpdateRole :execrows
UPDATE seeyon_agent_listing SET role = sqlc.arg(role)::text
WHERE id = sqlc.arg(id)::text::uuid AND source_workspace_id = sqlc.arg(workspace_id)::text::uuid
 AND owner_id = sqlc.arg(owner_id)::text::uuid AND withdrawn_at IS NULL AND latest_release_id IS NOT NULL;

-- name: SeeyonPlazaStoreGetRelease :one
SELECT r.package_content, r.package_sha256, r.id::text
FROM seeyon_agent_listing l JOIN seeyon_agent_release r ON r.listing_id = l.id
WHERE l.id = sqlc.arg(listing_id)::text::uuid AND l.source_workspace_id = sqlc.arg(workspace_id)::text::uuid
 AND ((sqlc.arg(release_id)::text = '' AND l.withdrawn_at IS NULL AND r.id = l.latest_release_id)
 OR (sqlc.arg(release_id)::text <> '' AND r.id::text = sqlc.arg(release_id)::text));

-- name: SeeyonPlazaStoreLockPublication :one
SELECT state, data FROM seeyon_agent_operation
WHERE id = sqlc.arg(id)::text::uuid AND owner_id = sqlc.arg(owner_id)::text::uuid AND workspace_id = sqlc.arg(workspace_id)::text::uuid
FOR UPDATE;

-- name: SeeyonPlazaStoreCreateListing :exec
INSERT INTO seeyon_agent_listing (id, owner_id, source_workspace_id, source_agent_id, author, name, name_key, description, role, product_line)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(owner_id)::text::uuid, sqlc.arg(workspace_id)::text::uuid, sqlc.arg(source_id)::text::uuid,
 sqlc.arg(author)::text, sqlc.arg(name)::text, sqlc.arg(name_key)::text, sqlc.arg(description)::text, sqlc.arg(role)::text, sqlc.arg(product_line)::text);

-- name: SeeyonPlazaStoreLockListingVersion :one
SELECT version FROM seeyon_agent_listing
WHERE id = sqlc.arg(id)::text::uuid AND owner_id = sqlc.arg(owner_id)::text::uuid AND source_workspace_id = sqlc.arg(workspace_id)::text::uuid
FOR UPDATE;

-- name: SeeyonPlazaStoreCreateRelease :exec
INSERT INTO seeyon_agent_release (id, listing_id, version, package_sha256, package_content, requirements, file_count)
VALUES (sqlc.arg(id)::text::uuid, sqlc.arg(listing_id)::text::uuid, sqlc.arg(version)::bigint, sqlc.arg(package_sha256)::text,
 sqlc.arg(package_content)::bytea, sqlc.arg(requirements)::jsonb, sqlc.arg(file_count)::integer);

-- name: SeeyonPlazaStorePublishListing :exec
UPDATE seeyon_agent_listing SET name = sqlc.arg(name)::text, name_key = sqlc.arg(name_key)::text, description = sqlc.arg(description)::text,
 role = COALESCE(NULLIF(sqlc.arg(role)::text, ''), role), product_line = sqlc.arg(product_line)::text, latest_release_id = sqlc.arg(release_id)::text::uuid,
 version = sqlc.arg(version)::bigint, withdrawn_at = NULL, updated_at = now()
WHERE id = sqlc.arg(id)::text::uuid AND owner_id = sqlc.arg(owner_id)::text::uuid;

-- name: SeeyonPlazaStorePublishOperation :exec
UPDATE seeyon_agent_operation SET state = sqlc.arg(state)::text, data = sqlc.arg(data)::jsonb, updated_at = now()
WHERE id = sqlc.arg(id)::text::uuid;

-- name: SeeyonPlazaStoreWithdrawListing :execrows
UPDATE seeyon_agent_listing SET withdrawn_at = now(), updated_at = now()
WHERE id = sqlc.arg(id)::text::uuid AND source_workspace_id = sqlc.arg(workspace_id)::text::uuid
 AND (owner_id = sqlc.arg(owner_id)::text::uuid OR sqlc.arg(workspace_admin)::boolean);

-- name: SeeyonPlazaStoreGetBinding :one
SELECT i.agent_id::text, i.owner_id::text, i.workspace_id::text, i.runtime_id::text, i.daemon_id, i.local_root,
 COALESCE(o.data->'selection'->>'project_id','')::text AS project_id,
 COALESCE(o.data->'receipt'->'bootstrap_files'->>'.agents/skills/workspace-compose/scripts/workspace-memory.mjs','')::text AS memory_reader_sha256
FROM seeyon_agent_installation i JOIN agent a ON a.id = i.agent_id LEFT JOIN seeyon_agent_operation o ON o.id = i.operation_id
WHERE i.agent_id = sqlc.arg(agent_id)::text::uuid;

-- name: SeeyonPlazaStoreDeleteConversationMessages :exec
DELETE FROM seeyon_agent_conversation_message
WHERE operation_id IN (SELECT id FROM seeyon_agent_operation WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid);

-- name: SeeyonPlazaStoreDeleteConversations :exec
DELETE FROM seeyon_agent_conversation WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaStoreDeleteInstallations :exec
DELETE FROM seeyon_agent_installation WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaStoreDeleteOperations :exec
DELETE FROM seeyon_agent_operation WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaStoreListOperations :many
SELECT ((data - 'draft' - 'receipt' - 'context') #- '{selection,memory_entries}')::jsonb AS data, state, created_at, updated_at
FROM seeyon_agent_operation WHERE owner_id = sqlc.arg(owner_id)::text::uuid AND workspace_id = sqlc.arg(workspace_id)::text::uuid
ORDER BY updated_at DESC, id DESC LIMIT 50;

-- name: SeeyonPlazaStoreAttachTask :execrows
UPDATE seeyon_agent_operation SET data = jsonb_set(data, '{task_id}', to_jsonb(sqlc.arg(task_id)::text)), updated_at = now()
WHERE id = sqlc.arg(id)::text::uuid AND COALESCE((data->>'attempt')::integer,0) = sqlc.arg(attempt)::bigint
 AND (COALESCE(data->>'task_id','') = '' OR data->>'task_id' = sqlc.arg(task_id)::text);

-- name: SeeyonPlazaStoreSaveSecret :execrows
UPDATE seeyon_agent_operation SET secret_ciphertext = sqlc.arg(ciphertext)::bytea, secret_expires_at = now() + interval '24 hours'
WHERE id = sqlc.arg(id)::text::uuid AND state IN ('pending','running') AND COALESCE((data->>'attempt')::integer,0) = sqlc.arg(attempt)::bigint;

-- name: SeeyonPlazaStoreExpireSecrets :exec
UPDATE seeyon_agent_operation SET secret_ciphertext = NULL, secret_expires_at = NULL WHERE secret_expires_at <= now();

-- name: SeeyonPlazaStoreLoadSecret :one
SELECT (CASE WHEN secret_expires_at > now() THEN secret_ciphertext ELSE NULL END)::bytea AS ciphertext
FROM seeyon_agent_operation WHERE id = sqlc.arg(id)::text::uuid AND state IN ('pending','running')
 AND COALESCE((data->>'attempt')::integer,0) = sqlc.arg(attempt)::bigint;

-- name: SeeyonPlazaStoreClearSecret :execrows
UPDATE seeyon_agent_operation SET secret_ciphertext = NULL, secret_expires_at = NULL
WHERE id = sqlc.arg(id)::text::uuid AND COALESCE((data->>'attempt')::integer,0) = sqlc.arg(attempt)::bigint;

-- name: SeeyonPlazaStoreListInstallations :many
SELECT i.agent_id::text, a.name, i.workspace_id::text, i.runtime_id::text, i.local_root,
 r.listing_id::text, i.release_id::text, i.operation_id::text, r.version, l.product_line, i.package_sha256
FROM seeyon_agent_installation i JOIN agent a ON a.id = i.agent_id
JOIN seeyon_agent_release r ON r.id = i.release_id JOIN seeyon_agent_listing l ON l.id = r.listing_id
WHERE i.owner_id = sqlc.arg(owner_id)::text::uuid AND a.owner_id = sqlc.arg(owner_id)::text::uuid
 AND i.workspace_id = sqlc.arg(workspace_id)::text::uuid AND a.workspace_id = sqlc.arg(workspace_id)::text::uuid AND a.archived_at IS NULL
ORDER BY i.created_at DESC LIMIT 100;

-- name: SeeyonPlazaStoreDeleteReleases :exec
DELETE FROM seeyon_agent_release
WHERE listing_id IN (SELECT id FROM seeyon_agent_listing WHERE source_workspace_id = sqlc.arg(workspace_id)::text::uuid);

-- name: SeeyonPlazaStoreDeleteListings :exec
DELETE FROM seeyon_agent_listing WHERE source_workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonPlazaStoreLockCompletion :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(operation_id)::text, 719432));

-- name: SeeyonPlazaStoreTryLockCompletion :one
SELECT pg_try_advisory_xact_lock(hashtextextended(sqlc.arg(operation_id)::text, 719432))::boolean AS acquired;

-- name: SeeyonPlazaStoreLockWorkspaceForPublish :one
-- Match the host workspace deletion protocol before locking operations/listings.
SELECT id FROM workspace WHERE id = sqlc.arg(workspace_id)::text::uuid FOR KEY SHARE;

-- name: SeeyonPlazaStoreLockWorkspaceForCleanup :one
SELECT id FROM workspace WHERE id = sqlc.arg(workspace_id)::text::uuid FOR UPDATE;
