-- name: SeeyonAgentWorkspaceLink :one
SELECT * FROM seeyon_agent_workspace_link
WHERE agent_id=$1 AND workspace_id=$2 AND owner_id=$3;

-- name: SeeyonLockAgentForWorkspaceLink :one
SELECT id FROM agent WHERE id=sqlc.arg(agent_id)::text::uuid AND owner_id=sqlc.arg(owner_id)::text::uuid
AND workspace_id=sqlc.arg(workspace_id)::text::uuid AND archived_at IS NULL AND kind='user' FOR UPDATE;

-- name: SeeyonSetAgentWorkspaceLink :exec
INSERT INTO seeyon_agent_workspace_link (agent_id,workspace_id,owner_id,runtime_id,daemon_id,local_root,generation)
VALUES ($1,$2,$3,$4,$5,$6,$7)
ON CONFLICT (agent_id) DO UPDATE SET workspace_id=excluded.workspace_id,owner_id=excluded.owner_id,
runtime_id=excluded.runtime_id,daemon_id=excluded.daemon_id,local_root=excluded.local_root,generation=excluded.generation,
snapshot=NULL,snapshot_order=NULL;

-- name: SeeyonSaveWorkspaceSnapshot :exec
INSERT INTO seeyon_agent_workspace_link (agent_id,workspace_id,owner_id,runtime_id,daemon_id,local_root,generation,snapshot,snapshot_order)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
ON CONFLICT (agent_id) DO UPDATE SET workspace_id=excluded.workspace_id,owner_id=excluded.owner_id,runtime_id=excluded.runtime_id,
daemon_id=excluded.daemon_id,local_root=excluded.local_root,generation=excluded.generation,snapshot=excluded.snapshot,snapshot_order=excluded.snapshot_order
WHERE (excluded.generation='' OR (seeyon_agent_workspace_link.generation=excluded.generation AND seeyon_agent_workspace_link.local_root=excluded.local_root))
 AND (seeyon_agent_workspace_link.snapshot_order IS NULL OR seeyon_agent_workspace_link.snapshot_order<=excluded.snapshot_order);

-- name: SeeyonDeleteWorkspaceLinks :exec
DELETE FROM seeyon_agent_workspace_link WHERE workspace_id=$1;

-- name: SeeyonPruneOrphanWorkspaceLinks :execrows
DELETE FROM seeyon_agent_workspace_link WHERE agent_id IN (
 SELECT l.agent_id FROM seeyon_agent_workspace_link l WHERE NOT EXISTS (
  SELECT 1 FROM agent a WHERE a.id=l.agent_id::uuid AND a.workspace_id=l.workspace_id::uuid AND a.owner_id=l.owner_id::uuid
 ) ORDER BY l.agent_id LIMIT 100
);

-- name: SeeyonManualWorkspaceRules :one
SELECT (l.snapshot->>'content')::text AS content
FROM seeyon_agent_workspace_link l
JOIN agent a ON a.id=l.agent_id::uuid AND a.owner_id=l.owner_id::uuid AND a.workspace_id=l.workspace_id::uuid
JOIN agent_runtime rt ON rt.id=a.runtime_id AND rt.id=l.runtime_id::uuid AND rt.workspace_id=a.workspace_id AND rt.owner_id=a.owner_id
WHERE l.workspace_id=$1 AND l.agent_id=$2 AND l.owner_id=$3 AND l.generation<>'' AND l.snapshot->>'has_rules'='true'
AND a.kind='user' AND a.archived_at IS NULL AND (COALESCE(a.confined_workdir,'')='' OR a.confined_workdir=l.local_root)
AND rt.daemon_id=l.daemon_id AND rt.runtime_mode='local'
AND NOT EXISTS (SELECT 1 FROM seeyon_agent_installation i WHERE i.agent_id=a.id);

-- name: SeeyonActiveWorkspaceGuidanceIO :one
SELECT EXISTS(SELECT 1 FROM seeyon_workspace_file_operation
WHERE runtime_id=$1 AND agent_id=$2 AND status='running' AND expires_at>clock_timestamp()
AND data->'input'->>'path'='AGENTS.md') AS busy;
