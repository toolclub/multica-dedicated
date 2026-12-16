-- name: SeeyonPlazaPlatformLock :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(workspace_id)::text || ':plaza-platform-skills', 0));

-- name: SeeyonPlazaPlatformMCP :one
UPDATE agent SET mcp_config=sqlc.narg(mcp_config)::jsonb, mcp_config_sealed=sqlc.narg(mcp_config_sealed)::bytea, updated_at=now()
WHERE id=sqlc.arg(id)::uuid AND workspace_id=sqlc.arg(workspace_id)::uuid AND owner_id=sqlc.arg(owner_id)::uuid
RETURNING *;
