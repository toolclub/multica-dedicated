-- name: SeeyonPlazaUpdateGetInstallation :one
SELECT i.operation_id::text, i.release_id::text, r.listing_id::text, i.local_root,
 i.runtime_id::text, i.owner_id::text, i.workspace_id::text
FROM seeyon_agent_installation i JOIN seeyon_agent_release r ON r.id = i.release_id
WHERE i.agent_id = sqlc.arg(agent_id)::text::uuid;

-- name: SeeyonPlazaUpdateLockInstallation :one
SELECT operation_id::text FROM seeyon_agent_installation
WHERE agent_id = sqlc.arg(agent_id)::text::uuid AND owner_id = sqlc.arg(owner_id)::text::uuid FOR UPDATE;

-- name: SeeyonPlazaUpdateLockAgent :one
SELECT id::text FROM agent
WHERE id = sqlc.arg(id)::text::uuid AND owner_id = sqlc.arg(owner_id)::text::uuid FOR UPDATE;

-- name: SeeyonPlazaUpdateAgentCapability :exec
UPDATE agent SET description = sqlc.arg(description)::text, instructions = sqlc.arg(instructions)::text,
 conversation_starters = sqlc.arg(conversation_starters)::jsonb, updated_at = now()
WHERE id = sqlc.arg(id)::text::uuid;
