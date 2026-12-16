-- name: SeeyonMemoryListingScope :one
SELECT l.owner_id::text AS owner_id, l.source_workspace_id::text AS workspace_id,
 COALESCE(l.latest_release_id::text, '')::text AS release_id,
 COALESCE(r.memory_seed_revision, 0)::integer AS seed_revision
FROM seeyon_agent_listing l LEFT JOIN seeyon_agent_release r ON r.id = l.latest_release_id AND r.listing_id = l.id
WHERE l.id = sqlc.arg(scope_id)::text::uuid AND l.source_workspace_id = sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonMemoryMarkSeeded :exec
UPDATE seeyon_agent_release SET memory_seed_revision = sqlc.arg(revision)::integer
WHERE id = sqlc.arg(release_id)::text::uuid AND listing_id = sqlc.arg(listing_id)::text::uuid
 AND memory_seed_revision < sqlc.arg(revision)::integer;

-- name: SeeyonMemoryAgentScope :one
SELECT COALESCE(a.owner_id::text,'')::text AS owner_id, a.workspace_id::text, COALESCE(r.listing_id::text,'')::text AS listing_id, COALESCE(rt.metadata,'{}'::jsonb)::jsonb AS runtime_metadata
FROM agent a LEFT JOIN agent_runtime rt ON rt.id=a.runtime_id LEFT JOIN seeyon_agent_installation i ON i.agent_id = a.id
LEFT JOIN seeyon_agent_release r ON r.id = i.release_id
WHERE a.id = sqlc.arg(scope_id)::text::uuid AND a.workspace_id = sqlc.arg(workspace_id)::text::uuid AND a.archived_at IS NULL AND a.kind='user';

-- name: SeeyonMemoryList :many
SELECT data, checksum, updated_at,last_confirmed_at FROM seeyon_agent_memory
WHERE workspace_id = sqlc.arg(workspace_id)::text::uuid AND scope = sqlc.arg(scope)::text AND scope_id = sqlc.arg(scope_id)::text::uuid AND NOT deleted
 AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (
      COALESCE(NULLIF(data->>'project_id','')::uuid,'00000000-0000-0000-0000-000000000000'::uuid)
      = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
ORDER BY updated_at DESC, id;

-- name: SeeyonMemoryGet :one
SELECT scope, scope_id::text, data, checksum, updated_at FROM seeyon_agent_memory
WHERE id = sqlc.arg(id)::text::uuid AND workspace_id = sqlc.arg(workspace_id)::text::uuid AND NOT deleted;

-- name: SeeyonMemoryGetCreateResult :one
SELECT data, checksum, updated_at, deleted, COALESCE(data->>'create_fingerprint', '')::text AS create_fingerprint
FROM seeyon_agent_memory
WHERE id=sqlc.arg(id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid
 AND scope=sqlc.arg(scope)::text AND scope_id=sqlc.arg(scope_id)::text::uuid;

-- name: SeeyonMemoryInsert :execrows
INSERT INTO seeyon_agent_memory (id,workspace_id,scope,scope_id,data,checksum)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(workspace_id)::text::uuid,sqlc.arg(scope)::text,sqlc.arg(scope_id)::text::uuid,sqlc.arg(data)::jsonb,sqlc.arg(checksum)::text)
ON CONFLICT (id) DO NOTHING;

-- name: SeeyonMemoryUpdate :execrows
UPDATE seeyon_agent_memory SET
 data=sqlc.arg(data)::jsonb
  || CASE WHEN data ? 'create_fingerprint' THEN jsonb_build_object('create_fingerprint',data->'create_fingerprint') ELSE '{}'::jsonb END
  || CASE WHEN data ? 'upload_anchor' THEN jsonb_build_object('upload_anchor',data->'upload_anchor') ELSE '{}'::jsonb END,
 checksum=sqlc.arg(checksum)::text, updated_at=now()
WHERE id=sqlc.arg(id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid AND checksum=sqlc.arg(previous_checksum)::text AND NOT deleted;

-- name: SeeyonMemoryDelete :execrows
UPDATE seeyon_agent_memory SET deleted=true, data=data-'content'-'summary'-'source_evidence', updated_at=now()
WHERE id=sqlc.arg(id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid AND checksum=sqlc.arg(checksum)::text AND NOT deleted;

-- name: SeeyonMemoryScopeLock :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(scope_key)::text, 0));

-- name: SeeyonMemoryDeliveryGet :one
SELECT data FROM seeyon_agent_memory_delivery WHERE task_id=sqlc.arg(task_id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid AND compacted_at IS NULL;

-- name: SeeyonMemoryDeliveryPut :one
WITH target AS MATERIALIZED (
 SELECT w.id FROM workspace w JOIN agent a ON a.workspace_id=w.id
 JOIN agent_task_queue t ON t.agent_id=a.id AND t.id=sqlc.arg(task_id)::text::uuid
 WHERE w.id=sqlc.arg(workspace_id)::text::uuid AND a.id=sqlc.arg(agent_id)::text::uuid AND a.archived_at IS NULL
 FOR KEY SHARE OF w
)
INSERT INTO seeyon_agent_memory_delivery (task_id,workspace_id,agent_id,data)
SELECT sqlc.arg(task_id)::text::uuid,sqlc.arg(workspace_id)::text::uuid,sqlc.arg(agent_id)::text::uuid,sqlc.arg(data)::jsonb FROM target
ON CONFLICT (task_id) DO UPDATE SET task_id=seeyon_agent_memory_delivery.task_id
WHERE seeyon_agent_memory_delivery.compacted_at IS NULL
RETURNING data;

-- name: SeeyonMemoryCleanupWorkspace :exec
DELETE FROM seeyon_agent_memory WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonMemoryCleanupDeliveries :exec
DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonMemoryHasAgentHistory :one
SELECT EXISTS(SELECT 1 FROM seeyon_agent_memory WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid AND scope='agent' AND scope_id=sqlc.arg(agent_id)::text::uuid)
 OR EXISTS(SELECT 1 FROM seeyon_agent_memory_delivery WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid) AS has_history;

-- name: SeeyonMemoryUnsafeContinuation :one
WITH history AS (
 SELECT t.workspace_id,t.originator_user_id,d.data->>'team_viewer' AS team_viewer,d.data->>'team_owner' AS team_owner,d.task_id AS delivery_id,d.data->'entries' AS entries,d.data->'had_private' AS had_private
 FROM agent_task_queue t LEFT JOIN seeyon_agent_memory_delivery d
   ON d.task_id=t.id AND d.workspace_id=t.workspace_id AND d.agent_id=t.agent_id
 WHERE t.workspace_id IN (sqlc.arg(workspace_id)::text::uuid,sqlc.arg(agent_workspace_id)::text::uuid)
   AND t.agent_id=sqlc.arg(agent_id)::text::uuid
   AND ((sqlc.arg(session_id)::text<>'' AND t.session_id=sqlc.arg(session_id)::text)
     OR (sqlc.arg(work_dir)::text<>'' AND t.work_dir=sqlc.arg(work_dir)::text))
)
SELECT (NOT EXISTS (SELECT 1 FROM history WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid)
 AND (NOT sqlc.arg(private_recipient)::bool
   OR EXISTS (SELECT 1 FROM seeyon_agent_memory_delivery d WHERE d.workspace_id=sqlc.arg(agent_workspace_id)::text::uuid AND d.agent_id=sqlc.arg(agent_id)::text::uuid)
   OR EXISTS (SELECT 1 FROM seeyon_agent_memory_event ev WHERE ev.workspace_id=sqlc.arg(agent_workspace_id)::text::uuid AND ev.scope='agent' AND ev.scope_id=sqlc.arg(agent_id)::text::uuid)))
 OR EXISTS (SELECT 1 FROM history h WHERE
  (NOT sqlc.arg(private_recipient)::bool OR h.originator_user_id IS DISTINCT FROM NULLIF(sqlc.arg(owner_id)::text,'')::uuid)
  AND NOT coalesce((sqlc.arg(team_viewer)::text<>'' AND h.team_viewer=sqlc.arg(team_viewer)::text
   AND h.originator_user_id::text=h.team_viewer AND h.team_owner=sqlc.arg(owner_id)::text
   AND h.workspace_id=sqlc.arg(workspace_id)::text::uuid),false)
  AND (h.had_private='true'::jsonb OR EXISTS (SELECT 1 FROM jsonb_array_elements(h.entries) e WHERE e->>'scope'='agent')
   OR (h.delivery_id IS NULL AND (
     h.originator_user_id IS NULL OR h.originator_user_id=NULLIF(sqlc.arg(owner_id)::text,'')::uuid
     OR EXISTS (SELECT 1 FROM seeyon_agent_memory m WHERE m.workspace_id=h.workspace_id
       AND m.scope='agent' AND m.scope_id=sqlc.arg(agent_id)::text::uuid)
     OR EXISTS (SELECT 1 FROM seeyon_agent_memory_delivery d WHERE d.workspace_id=h.workspace_id
       AND d.agent_id=sqlc.arg(agent_id)::text::uuid)
     OR EXISTS (SELECT 1 FROM seeyon_agent_memory_event ev WHERE ev.workspace_id=h.workspace_id
       AND ev.scope='agent' AND ev.scope_id=sqlc.arg(agent_id)::text::uuid)
   ))))
 AS unsafe;

-- name: SeeyonMemoryLatestSessionDelivery :one
SELECT d.data
FROM agent_task_queue t
JOIN seeyon_agent_memory_delivery d
 ON d.task_id=t.id AND d.workspace_id=t.workspace_id AND d.agent_id=t.agent_id
WHERE t.workspace_id=sqlc.arg(workspace_id)::text::uuid
 AND t.agent_id=sqlc.arg(agent_id)::text::uuid
 AND t.session_id=sqlc.arg(session_id)::text
 AND t.id<>sqlc.arg(current_task_id)::text::uuid
 AND t.status='completed'
ORDER BY t.completed_at DESC NULLS LAST, t.created_at DESC, t.id DESC
LIMIT 1;

-- name: SeeyonMemoryDeliveryView :one
SELECT d.data,d.delivered_at,COALESCE(a.owner_id::text,'')::text AS owner_id,COALESCE(t.originator_user_id::text,'')::text AS originator_id
FROM seeyon_agent_memory_delivery d JOIN agent a ON a.id=d.agent_id JOIN agent_task_queue t ON t.id=d.task_id
WHERE d.task_id=sqlc.arg(task_id)::text::uuid AND d.workspace_id=sqlc.arg(workspace_id)::text::uuid AND a.workspace_id=d.workspace_id;

-- name: SeeyonMemoryDeliveryAck :execrows
UPDATE seeyon_agent_memory_delivery SET delivered_at=COALESCE(delivered_at,now()),
 data=jsonb_set(data,'{delivery_location}',to_jsonb(sqlc.arg(delivery_location)::text))
WHERE task_id=sqlc.arg(task_id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid AND agent_id=sqlc.arg(agent_id)::text::uuid
 AND data->>'checksum'=sqlc.arg(checksum)::text;

-- name: SeeyonMemoryRunPending :one
SELECT EXISTS (
 SELECT 1 FROM agent_task_queue t JOIN agent a ON a.id=t.agent_id
 JOIN agent_runtime rt ON rt.id=COALESCE(t.runtime_id,a.runtime_id)
 WHERE t.id=sqlc.arg(task_id)::text::uuid AND t.workspace_id=sqlc.arg(workspace_id)::text::uuid
 AND t.status IN ('queued','dispatched','running')
 AND a.kind='user' AND a.archived_at IS NULL AND a.workspace_id=t.workspace_id
 AND rt.metadata @> '{"capabilities":["seeyon-agent-memory-v2"]}'::jsonb
 AND (
  EXISTS(SELECT 1 FROM seeyon_agent_installation i JOIN seeyon_agent_release r ON r.id=i.release_id WHERE i.agent_id=a.id)
  OR (a.owner_id=t.originator_user_id AND a.runtime_id=rt.id AND rt.owner_id=a.owner_id AND rt.workspace_id=a.workspace_id AND rt.runtime_mode='local'
      AND EXISTS (SELECT 1 FROM seeyon_agent_workspace_link l WHERE l.agent_id=a.id::text AND l.workspace_id=a.workspace_id::text
        AND l.owner_id=a.owner_id::text AND l.runtime_id=rt.id::text AND l.daemon_id=rt.daemon_id
        AND l.generation<>'' AND l.snapshot->>'has_rules'='true' AND (COALESCE(a.confined_workdir,'')='' OR a.confined_workdir=l.local_root)))
  OR EXISTS(SELECT 1 FROM seeyon_agent_memory m WHERE m.workspace_id=t.workspace_id AND m.scope='agent' AND m.scope_id=a.id)
  OR EXISTS(SELECT 1 FROM seeyon_agent_memory_delivery d WHERE d.workspace_id=t.workspace_id AND d.agent_id=a.id)
 )
 AND (a.owner_id=sqlc.arg(user_id)::text::uuid OR t.originator_user_id=sqlc.arg(user_id)::text::uuid)
) AS pending;

-- name: SeeyonMemoryFreezeInstallation :one
UPDATE seeyon_agent_operation
SET data=jsonb_set(data,'{context,memory_bundle}',COALESCE(NULLIF(data#>'{context,memory_bundle}','null'::jsonb),sqlc.arg(bundle)::jsonb)),updated_at=now()
WHERE id=sqlc.arg(operation_id)::text::uuid AND owner_id=sqlc.arg(owner_id)::text::uuid
 AND state IN ('pending','running','installed') AND data->>'task_id'=sqlc.arg(task_id)::text
 AND COALESCE((data->>'attempt')::int,0)=sqlc.arg(attempt)::int
RETURNING data;

-- name: SeeyonMemoryImportEntries :exec
WITH target AS MATERIALIZED (
 SELECT w.id FROM workspace w JOIN seeyon_agent_listing l ON l.source_workspace_id=w.id
 WHERE w.id=sqlc.arg(workspace_id)::text::uuid AND l.id=sqlc.arg(scope_id)::text::uuid FOR KEY SHARE OF w
), seed AS (
 INSERT INTO seeyon_agent_memory (id,workspace_id,scope,scope_id,data,checksum)
 SELECT (sqlc.arg(entries)::jsonb->0->>'id')::uuid,sqlc.arg(workspace_id)::text::uuid,'listing',sqlc.arg(scope_id)::text::uuid,
 sqlc.arg(entries)::jsonb->0,sqlc.arg(entries)::jsonb->0->>'checksum' FROM target
 ON CONFLICT (id) DO NOTHING RETURNING id
)
INSERT INTO seeyon_agent_memory (id,workspace_id,scope,scope_id,data,checksum)
SELECT (item.data->>'id')::uuid,sqlc.arg(workspace_id)::text::uuid,'listing',sqlc.arg(scope_id)::text::uuid,item.data,item.data->>'checksum'
FROM jsonb_array_elements(sqlc.arg(entries)::jsonb) WITH ORDINALITY AS item(data,position)
WHERE item.position>1 AND EXISTS(SELECT 1 FROM seed)
ON CONFLICT (id) DO NOTHING;


-- name: SeeyonMemorySeedExists :one
SELECT EXISTS(SELECT 1 FROM seeyon_agent_memory WHERE id=sqlc.arg(id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid) AS present;

-- name: SeeyonMemoryCompactDeliveries :execrows
WITH candidates AS MATERIALIZED (
 SELECT d.task_id FROM seeyon_agent_memory_delivery d JOIN agent_task_queue t ON t.id=d.task_id
 WHERE d.compacted_at IS NULL AND d.created_at<sqlc.arg(cutoff)::timestamptz
 AND t.status IN ('completed','failed','cancelled') AND COALESCE(t.completed_at,t.created_at)<sqlc.arg(cutoff)::timestamptz
 ORDER BY d.created_at,d.task_id LIMIT 100 FOR UPDATE OF d SKIP LOCKED
),
-- Index presence alone is not a use. Count a selected entry or a reference
-- to its specific detail file in a read tool or shell command on this task.
detail_reads AS MATERIALIZED (
 SELECT hit.* FROM candidates c JOIN seeyon_memory_detail_read hit ON hit.task_id=c.task_id
), uses AS (
 SELECT d.workspace_id,d.agent_id,e->>'id' AS id,max(coalesce(t.completed_at,d.delivered_at)) AS used_at
 FROM candidates c JOIN seeyon_agent_memory_delivery d USING(task_id) JOIN agent_task_queue t ON t.id=d.task_id
 CROSS JOIN LATERAL jsonb_array_elements(d.data->'entries') e
 WHERE d.delivered_at IS NOT NULL AND e->>'scope'='agent'
 AND (e->>'selected'='true' OR EXISTS(SELECT 1 FROM detail_reads hit WHERE hit.task_id=c.task_id AND hit.id=e->>'id'))
 GROUP BY d.workspace_id,d.agent_id,e->>'id'
), touch AS (
 UPDATE seeyon_agent_memory m SET last_used_at=u.used_at FROM uses u WHERE m.workspace_id=u.workspace_id
 AND m.id=CASE WHEN u.id ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' THEN u.id::uuid END AND m.scope='agent'
 AND m.scope_id=u.agent_id AND m.data->>'source_type'='auto_extracted' AND NOT m.deleted AND m.last_used_at<u.used_at
)
UPDATE seeyon_agent_memory_delivery d SET compacted_at=now(),
 data=(d.data-'root')
  || jsonb_build_object('entries',COALESCE((SELECT jsonb_agg(e-'content'-'summary') FROM jsonb_array_elements(d.data->'entries') e),'[]'::jsonb))
  || COALESCE(
   (SELECT jsonb_build_object('summary_checksums', jsonb_object_agg(e->>'id', encode(sha256(convert_to(e->>'summary','UTF8')),'hex')))
    FROM jsonb_array_elements(d.data->'entries') e
    WHERE COALESCE(e->>'id','')<>'' AND COALESCE(e->>'summary','')<>''),
   '{}'::jsonb
  )
FROM candidates c WHERE d.task_id=c.task_id;

-- name: SeeyonMemoryPruneDeliveryMetadata :execrows
WITH candidates AS MATERIALIZED (
 SELECT d.task_id FROM seeyon_agent_memory_delivery d LEFT JOIN agent_task_queue t ON t.id=d.task_id LEFT JOIN agent a ON a.id=d.agent_id
 WHERE t.id IS NULL OR a.id IS NULL OR (
  d.created_at<sqlc.arg(cutoff)::timestamptz AND t.status IN ('completed','failed','cancelled')
  AND (
   t.session_id IS NULL OR t.session_id=''
   OR EXISTS(
    SELECT 1 FROM agent_task_queue r
    WHERE r.workspace_id=t.workspace_id AND r.agent_id=t.agent_id AND r.retired_session_id=t.session_id
   )
  )
 )
 ORDER BY d.created_at,d.task_id LIMIT 100 FOR UPDATE OF d SKIP LOCKED
)
DELETE FROM seeyon_agent_memory_delivery d USING candidates c WHERE d.task_id=c.task_id;

-- name: SeeyonMemoryPruneOrphanEntries :execrows
WITH candidates AS MATERIALIZED (
 SELECT m.id FROM seeyon_agent_memory m
 WHERE (m.scope='agent' AND NOT EXISTS(SELECT 1 FROM agent a WHERE a.id=m.scope_id AND a.workspace_id=m.workspace_id))
 OR (m.scope='listing' AND NOT EXISTS(SELECT 1 FROM seeyon_agent_listing l WHERE l.id=m.scope_id AND l.source_workspace_id=m.workspace_id))
 OR NOT EXISTS(SELECT 1 FROM workspace w WHERE w.id=m.workspace_id)
 ORDER BY m.updated_at,m.id LIMIT 100 FOR UPDATE OF m SKIP LOCKED
)
DELETE FROM seeyon_agent_memory m USING candidates c WHERE m.id=c.id;

-- name: SeeyonMemoryRedactPrivateSnapshot :one
UPDATE seeyon_agent_memory_delivery SET data=sqlc.arg(data)::jsonb || jsonb_strip_nulls(jsonb_build_object('scoped_project_id', data->'scoped_project_id')) || jsonb_build_object('had_private',
 COALESCE(data->'had_private'='true'::jsonb,false) OR EXISTS (SELECT 1 FROM jsonb_array_elements(data->'entries') e WHERE e->>'scope'='agent')), delivered_at=NULL
WHERE task_id=sqlc.arg(task_id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid AND data->>'checksum'=sqlc.arg(previous_checksum)::text
RETURNING data;

-- name: SeeyonMemoryWriteEvent :exec
INSERT INTO seeyon_agent_memory_event(id,workspace_id,scope,scope_id,memory_id,actor_id,action,title,entry_status,previous_checksum,checksum)
VALUES(sqlc.arg(id)::text::uuid,sqlc.arg(workspace_id)::text::uuid,sqlc.arg(scope)::text,sqlc.arg(scope_id)::text::uuid,sqlc.arg(memory_id)::text::uuid,sqlc.arg(actor_id)::text::uuid,sqlc.arg(action)::text,sqlc.arg(title)::text,sqlc.arg(entry_status)::text,sqlc.arg(previous_checksum)::text,sqlc.arg(checksum)::text);

-- name: SeeyonMemoryListEvents :many
SELECT e.id::text,e.memory_id::text,e.title,e.action,e.actor_id::text,e.created_at,e.previous_checksum,e.checksum
FROM seeyon_agent_memory_event e
JOIN seeyon_agent_memory m ON m.id=e.memory_id AND m.workspace_id=e.workspace_id AND m.scope=e.scope AND m.scope_id=e.scope_id
WHERE e.workspace_id=sqlc.arg(workspace_id)::text::uuid AND e.scope=sqlc.arg(scope)::text AND e.scope_id=sqlc.arg(scope_id)::text::uuid
 AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (
      COALESCE(NULLIF(m.data->>'project_id','')::uuid,'00000000-0000-0000-0000-000000000000'::uuid)
      = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
 AND (e.scope<>'agent' OR EXISTS(SELECT 1 FROM agent a WHERE a.id=e.scope_id AND a.workspace_id=e.workspace_id AND a.owner_id=sqlc.arg(viewer_id)::text::uuid AND m.data->>'updated_by'=a.owner_id::text))
 AND (sqlc.arg(owner)::boolean OR (e.entry_status='active' AND NOT m.deleted AND m.data->>'status'='active'))
ORDER BY e.created_at DESC,e.id DESC LIMIT 20;

-- name: SeeyonMemoryCleanupEvents :exec
DELETE FROM seeyon_agent_memory_event WHERE workspace_id=sqlc.arg(workspace_id)::text::uuid;

-- name: SeeyonMemoryPruneEvents :execrows
WITH candidates AS MATERIALIZED (
 SELECT e.id FROM seeyon_agent_memory_event e WHERE e.created_at<sqlc.arg(cutoff)::timestamptz
 OR NOT EXISTS(SELECT 1 FROM workspace w WHERE w.id=e.workspace_id)
 OR (e.scope='agent' AND NOT EXISTS(SELECT 1 FROM agent a WHERE a.id=e.scope_id AND a.workspace_id=e.workspace_id))
 OR (e.scope='listing' AND NOT EXISTS(SELECT 1 FROM seeyon_agent_listing l WHERE l.id=e.scope_id AND l.source_workspace_id=e.workspace_id))
 ORDER BY e.created_at,e.id LIMIT 100 FOR UPDATE OF e SKIP LOCKED
)
DELETE FROM seeyon_agent_memory_event e USING candidates c WHERE e.id=c.id;

-- name: SeeyonPublishSelectedMemories :exec
-- Reconcile only copies managed by publication. Owner edits and tombstones
-- remain authoritative; omission of the selection by older clients does not
-- invoke this statement. An explicitly deselected unedited copy can be added
-- again on a later release.
WITH selected AS MATERIALIZED (
 SELECT (m.value->>'id')::uuid AS id, m.value AS data, m.value->>'checksum' AS checksum
 FROM jsonb_array_elements(sqlc.arg(entries)::jsonb) AS m(value)
), removed AS (
 DELETE FROM seeyon_agent_memory old
 WHERE old.workspace_id=sqlc.arg(workspace_id)::text::uuid AND old.scope='listing' AND old.scope_id=sqlc.arg(listing_id)::text::uuid
 AND old.data->>'source_type'=sqlc.arg(source_type)::text AND NOT old.deleted AND old.data->>'status'='active'
 AND NOT coalesce((old.data->>'manually_edited')::boolean,false)
 AND NOT EXISTS (SELECT 1 FROM selected WHERE selected.id=old.id)
)
INSERT INTO seeyon_agent_memory AS old (id,workspace_id,scope,scope_id,data,checksum)
 SELECT selected.id,sqlc.arg(workspace_id)::text::uuid,'listing',sqlc.arg(listing_id)::text::uuid,selected.data,selected.checksum FROM selected
ON CONFLICT (id) DO UPDATE SET data=excluded.data,checksum=excluded.checksum,updated_at=now()
 WHERE old.workspace_id=excluded.workspace_id AND old.scope='listing' AND old.scope_id=excluded.scope_id
 AND NOT old.deleted AND old.data->>'source_type'=sqlc.arg(source_type)::text AND old.data->>'status'='active'
 AND NOT coalesce((old.data->>'manually_edited')::boolean,false) AND old.checksum<>excluded.checksum;
