-- name: SeeyonWorkspaceMemoryImportSuperseded :one
SELECT EXISTS(
 SELECT 1 FROM seeyon_workspace_file_operation op
 WHERE op.workspace_id = sqlc.arg(workspace_id)::text AND op.agent_id = sqlc.arg(agent_id)::text
   AND op.owner_id = sqlc.arg(owner_id)::text AND op.status='completed'
   AND op.data->'input'->>'action'='import_memory'
   AND (op.created_at, op.id) > (sqlc.arg(created_at)::timestamptz, sqlc.arg(id)::text)
) AS superseded;
