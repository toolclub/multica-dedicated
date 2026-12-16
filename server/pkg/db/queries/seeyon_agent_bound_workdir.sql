-- name: SeeyonSetAgentBoundWorkdir :execrows
UPDATE agent SET bound_workdir = sqlc.narg('bound_workdir'), updated_at = now()
WHERE id = sqlc.arg('agent_id') AND workspace_id = sqlc.arg('workspace_id')
  AND owner_id = sqlc.arg('owner_id') AND kind = 'user' AND archived_at IS NULL;
