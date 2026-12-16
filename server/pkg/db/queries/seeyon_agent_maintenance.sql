-- name: SeeyonAgentMaintenanceAccess :one
SELECT a.owner_id::text AS owner_id,
  (u.is_super_admin OR m.role IN ('owner','admin') OR a.owner_id=u.id OR grants.workspace_wide) AS can_manage
FROM agent a
JOIN "user" u ON u.id=sqlc.arg(viewer_id)::text::uuid
LEFT JOIN member m ON m.workspace_id=a.workspace_id AND m.user_id=u.id
CROSS JOIN LATERAL (
  SELECT EXISTS(SELECT 1 FROM agent_invocation_target t WHERE t.agent_id=a.id AND t.target_type='workspace' AND t.target_id=a.workspace_id AND a.permission_mode='public_to') AS workspace_wide,
         EXISTS(SELECT 1 FROM agent_invocation_target t WHERE t.agent_id=a.id AND t.target_type='member' AND t.target_id=u.id AND a.permission_mode='public_to') AS individual
) grants
WHERE a.id=sqlc.arg(agent_id)::text::uuid AND a.workspace_id=sqlc.arg(workspace_id)::text::uuid
  AND a.kind='user' AND a.archived_at IS NULL AND a.owner_id IS NOT NULL AND COALESCE(a.system_key,'')=''
  AND (u.is_super_admin OR (m.id IS NOT NULL AND
       (a.owner_id=u.id OR m.role IN ('owner','admin') OR grants.workspace_wide OR grants.individual)));

-- name: SeeyonSharedWorkdirs :many
SELECT DISTINCT (resource_ref->>'local_path')::text AS path FROM project_resource
WHERE workspace_id=sqlc.arg(workspace_id) AND created_by=sqlc.arg(owner_id) AND resource_type='local_directory'
AND resource_ref->>'daemon_id'=sqlc.arg(daemon)::text
AND COALESCE(NULLIF(resource_ref->>'execution_mode',''),'in_place')='in_place'
AND COALESCE(resource_ref->>'local_path','')<>'' ORDER BY path;


-- name: SeeyonLockAgentForMaintenance :one
-- Serialize changes to permission mode, targets, owner and runtime with management writes.
SELECT id FROM agent WHERE id=sqlc.arg(agent_id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid
AND kind='user' AND archived_at IS NULL FOR SHARE;
