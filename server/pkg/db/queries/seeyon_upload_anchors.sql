-- name: SeeyonUploadMemoryOrigins :many
-- Tombstones retain only location hashes. Include them so reimport cannot undo
-- an owner's deletion, even after old job receipts have expired.
SELECT id::text, data, checksum, deleted
FROM seeyon_agent_memory
WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid AND scope='agent'
 AND scope_id=sqlc.arg(agent_id)::text::uuid AND data->>'updated_by'=sqlc.arg(owner_id)::text
 AND data->>'source_type'='upload'
 AND (data->'upload_anchor'->>'source'=sqlc.arg(source_key)::text
   OR id::text=ANY(sqlc.arg(prior_ids)::text[])
   OR (NOT (data ? 'upload_anchor') AND data->>'source_file'=sqlc.arg(filename)::text))
ORDER BY id;

-- name: SeeyonUploadRememberOrigin :execrows
UPDATE seeyon_agent_memory SET data=jsonb_set(data,'{upload_anchor}',sqlc.arg(anchor)::jsonb)
WHERE id=sqlc.arg(id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid
 AND scope='agent' AND scope_id=sqlc.arg(agent_id)::text::uuid AND data->>'updated_by'=sqlc.arg(owner_id)::text
 AND data->>'source_type'='upload' AND checksum=sqlc.arg(checksum)::text;
