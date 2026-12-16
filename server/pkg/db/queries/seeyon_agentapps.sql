-- name: SeeyonListAgentAppBindings :many
SELECT * FROM seeyon_agent_app_binding WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid ORDER BY app_id;
-- name: SeeyonSaveAgentAppBinding :execrows
INSERT INTO seeyon_agent_app_binding(workspace_id,agent_id,app_id,revision,data)
SELECT sqlc.arg(workspace_id)::text::uuid,sqlc.arg(agent_id)::text::uuid,sqlc.arg(app_id),1,sqlc.arg(data) WHERE sqlc.arg(expected_revision)::bigint=0
ON CONFLICT (workspace_id,agent_id,app_id) DO NOTHING;
-- name: SeeyonUpdateAgentAppBinding :execrows
UPDATE seeyon_agent_app_binding SET data=sqlc.arg(data),revision=revision+1,updated_at=now()
WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND app_id=sqlc.arg(app_id) AND revision=sqlc.arg(expected_revision);
-- name: SeeyonDeleteAgentAppBinding :execrows
DELETE FROM seeyon_agent_app_binding WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND app_id=sqlc.arg(app_id) AND revision=sqlc.arg(expected_revision);
-- name: SeeyonDeleteAgentAppBindingsForAgent :exec
DELETE FROM seeyon_agent_app_binding WHERE agent_id=sqlc.arg(agent_id)::text::uuid;
-- name: SeeyonDeleteAgentAppBindingsForWorkspace :exec
DELETE FROM seeyon_agent_app_binding WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid;
-- name: SeeyonLockAgentForAppBinding :one
SELECT id FROM agent WHERE id=sqlc.arg(agent_id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid AND archived_at IS NULL FOR KEY SHARE;
