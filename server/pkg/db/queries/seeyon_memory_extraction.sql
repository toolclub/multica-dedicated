-- name: SeeyonPinExtractionStart :exec
-- Capture the daemon's actual starting route and the project in its claim payload.
-- Repeated starts of the same generation cannot substitute a different binding.
INSERT INTO seeyon_agent_memory_extraction(task_id,agent_id,workspace_id,owner_id,runtime_id,daemon_id,model,provider,route,status,dispatch_generation,project_id,owner_input_digest,contributor_id)
SELECT t.id,a.id,a.workspace_id,a.owner_id,rt.id,rt.daemon_id,COALESCE(a.model,''),rt.provider,rt.metadata->>'memory_extraction_route',
 'prepared',t.dispatched_at,NULLIF(sqlc.arg(project)::text,'')::uuid,sqlc.arg(owner_input_digest)::text,NULLIF(t.originator_user_id,a.owner_id)
FROM agent_task_queue t JOIN agent a ON a.id=t.agent_id AND a.workspace_id=t.workspace_id
JOIN agent_runtime rt ON rt.id=t.runtime_id AND rt.id=a.runtime_id AND rt.workspace_id=a.workspace_id AND rt.owner_id=a.owner_id
JOIN member m ON m.workspace_id=a.workspace_id AND m.user_id=a.owner_id
JOIN seeyon_extraction_project scope ON scope.task_id=t.id
WHERE t.id=sqlc.arg(task)::text::uuid AND t.status='running' AND t.dispatched_at=sqlc.arg(generation)::timestamptz
 AND (EXISTS(SELECT 1 FROM seeyon_memory_extraction_task_origin o WHERE o.task_id=sqlc.arg(task)::text::uuid)
   OR (scope.project_key<>'' AND EXISTS(SELECT 1 FROM seeyon_memory_node_run r WHERE r.task_id=sqlc.arg(task)::text::uuid)))
 AND t.originator_source='direct_human' AND t.delegated_from_task_id IS NULL AND t.autopilot_run_id IS NULL
 AND t.parent_task_id IS NULL AND t.squad_id IS NULL AND t.regenerate_quick_actions_for IS NULL
 AND a.kind='user' AND a.archived_at IS NULL
 AND rt.id=sqlc.arg(runtime)::text::uuid AND t.originator_user_id=sqlc.arg(originator)::text::uuid
 AND (a.owner_id=t.originator_user_id OR EXISTS (SELECT 1 FROM seeyon_memory_team_issue team WHERE team.task_id=sqlc.arg(task)::text::uuid)
   OR EXISTS(SELECT 1 FROM seeyon_memory_member_chat c WHERE c.task_id=sqlc.arg(task)::text::uuid)) AND rt.daemon_id=sqlc.arg(daemon)::text
 AND rt.provider=sqlc.arg(provider)::text AND rt.runtime_mode='local' AND rt.profile_id IS NULL
 AND COALESCE(a.model,'')=sqlc.arg(model)::text AND rt.metadata->>'memory_extraction_route'=sqlc.arg(route)::text
 AND rt.metadata->'capabilities' ? 'seeyon-memory-extraction-v1'
 AND scope.project_key=sqlc.arg(project)::text
 AND (scope.project_key='' OR EXISTS(SELECT 1 FROM project p WHERE p.id=NULLIF(sqlc.arg(project)::text,'')::uuid AND p.workspace_id=t.workspace_id))
 AND COALESCE(t.runtime_credential_overlay,'{}'::jsonb) IN ('{}'::jsonb,'null'::jsonb,'[]'::jsonb)
 AND COALESCE(a.custom_env,'{}'::jsonb) IN ('{}'::jsonb,'null'::jsonb) AND COALESCE(a.custom_args,'[]'::jsonb) IN ('[]'::jsonb,'null'::jsonb)
ON CONFLICT(task_id) DO UPDATE SET agent_id=excluded.agent_id,workspace_id=excluded.workspace_id,owner_id=excluded.owner_id,
 runtime_id=excluded.runtime_id,daemon_id=excluded.daemon_id,model=excluded.model,provider=excluded.provider,route=excluded.route,
 dispatch_generation=excluded.dispatch_generation, project_id=excluded.project_id,owner_input_digest=excluded.owner_input_digest, contributor_id=excluded.contributor_id, updated_at=clock_timestamp()
WHERE seeyon_agent_memory_extraction.status='prepared' AND seeyon_agent_memory_extraction.dispatch_generation<excluded.dispatch_generation;

-- name: SeeyonExtractionDue :one
-- Most heartbeats have no work. Avoid planning the full eligibility view
-- on those polls. The pending query still checks every authorization field.
SELECT EXISTS (
 SELECT 1 FROM seeyon_agent_memory_extraction j
 WHERE j.workspace_id=sqlc.arg(workspace)::text::uuid AND j.owner_id=sqlc.arg(owner)::text::uuid
 AND j.runtime_id=sqlc.arg(runtime)::text::uuid AND (sqlc.arg(daemon)::text='' OR j.daemon_id=sqlc.arg(daemon))
 AND j.status IN ('pending','retry','leased') AND j.available_at<=now()
);

-- name: SeeyonExtractionPending :many
SELECT j.task_id::text FROM seeyon_agent_memory_extraction j JOIN seeyon_memory_extraction_input s
USING(task_id,agent_id,workspace_id,owner_id,runtime_id,daemon_id,model,provider,route)
WHERE j.workspace_id=sqlc.arg(workspace)::text::uuid AND j.owner_id=sqlc.arg(owner)::text::uuid
 AND j.runtime_id=sqlc.arg(runtime)::text::uuid AND (sqlc.arg(daemon)::text='' OR j.daemon_id=sqlc.arg(daemon))
 AND j.status IN ('pending','retry','leased') AND j.available_at<=now()
ORDER BY j.available_at,j.task_id LIMIT 3;

-- name: SeeyonExtractionLock :one
SELECT j.* FROM seeyon_agent_memory_extraction j JOIN seeyon_memory_extraction_input s
USING(task_id,agent_id,workspace_id,owner_id,runtime_id,daemon_id,model,provider,route)
WHERE j.task_id=sqlc.arg(task)::text::uuid AND j.workspace_id=sqlc.arg(workspace)::text::uuid AND j.owner_id=sqlc.arg(owner)::text::uuid
AND j.runtime_id=sqlc.arg(runtime)::text::uuid AND j.daemon_id=sqlc.arg(daemon)::text
FOR UPDATE OF j;

-- name: SeeyonExtractionEvidence :one
SELECT (s.chat_session_id IS NOT NULL)::boolean AS from_chat, (s.chat_session_id IS NOT NULL AND s.author_id<>s.owner_id)::boolean AS member_chat,
 EXISTS(SELECT 1 FROM seeyon_memory_node_run r WHERE r.task_id=s.task_id AND r.accepted) AS accepted_node,
 coalesce(s.pinned_project_id::text,'')::text AS project_id, s.model::text, s.author_id::text AS author_id, coalesce(t.issue_id,t.chat_session_id)::text AS thread_id, t.created_at AS observed_at, (s.chat_session_id IS NOT NULL OR s.trigger_comment_id IS NOT NULL OR EXISTS (
 SELECT 1 FROM activity_log original WHERE original.workspace_id=s.workspace_id AND original.issue_id=s.issue_id
 AND original.actor_type='member' AND original.actor_id=s.author_id AND original.action='created'
 AND original.details->>'seeyon_title_digest'=encode(sha256(convert_to(s.owner_input,'UTF8')),'hex')
 ))::boolean AS authored, coalesce(CASE WHEN octet_length(s.result->>'output')<=24576 THEN s.result->>'output' END,'')::text AS output,
 s.owner_input::text AS input,
 ARRAY(
   SELECT recent.content FROM (
     SELECT c.content, su.delivered_at, su.comment_id FROM task_supplement su
     JOIN comment c ON c.id=su.comment_id AND c.workspace_id=su.workspace_id AND c.issue_id=su.issue_id
     WHERE su.task_id=s.task_id AND su.workspace_id=s.workspace_id AND su.issue_id=s.issue_id
       AND su.author_id=s.author_id AND c.author_type='member' AND c.author_id=su.author_id
       AND c.source_task_id IS NULL AND c.via_plugin_id IS NULL AND c.deleted_at IS NULL AND c.revision=1
       AND su.status='delivered' AND su.attempt_count>0 AND su.created_at>=t.dispatched_at AND su.delivered_at<=t.completed_at
       AND octet_length(c.content) BETWEEN 1 AND 8192
     ORDER BY su.delivered_at DESC,su.comment_id DESC LIMIT 3
   ) recent ORDER BY recent.delivered_at,recent.comment_id
 )::text[] AS owner_supplements
FROM seeyon_memory_extraction_input s JOIN agent_task_queue t ON t.id=s.task_id WHERE s.task_id=sqlc.arg(task)::text::uuid;

-- name: SeeyonExtractionLease :one
UPDATE seeyon_agent_memory_extraction SET status='leased', attempts=attempts+1,updated_at=clock_timestamp(),
 available_at=clock_timestamp()+interval '4 minutes',claim_token=$2,report_digest=$3
WHERE task_id=$1 AND available_at<=clock_timestamp() AND status IN ('pending','retry','leased')
RETURNING available_at;

-- name: SeeyonExtractionFinish :exec
UPDATE seeyon_agent_memory_extraction SET status=sqlc.arg(status),report_digest=sqlc.arg(digest), attempts=GREATEST(attempts-sqlc.arg(preemption)::integer,0),
 available_at=clock_timestamp()+(interval '1 second'*greatest(30*attempts*attempts,sqlc.arg(retry_after_seconds)::int)),updated_at=clock_timestamp()
WHERE task_id=sqlc.arg(task);

-- name: SeeyonExtractionForgetWorkspace :exec
DELETE FROM seeyon_agent_memory_extraction WHERE workspace_id=sqlc.arg(workspace)::text::uuid;

-- name: SeeyonPruneExtractions :execrows
DELETE FROM seeyon_agent_memory_extraction WHERE task_id IN (
 SELECT j.task_id FROM seeyon_agent_memory_extraction j WHERE (j.updated_at < now()-interval '30 days'
 AND (j.status NOT IN ('pending','retry','leased')
 OR NOT EXISTS (SELECT 1 FROM seeyon_memory_extraction_input s WHERE s.task_id=j.task_id)))
 OR NOT EXISTS(SELECT 1 FROM agent_task_queue t WHERE t.id=j.task_id AND t.agent_id=j.agent_id)
 OR NOT EXISTS(SELECT 1 FROM agent a WHERE a.id=j.agent_id AND a.workspace_id=j.workspace_id AND a.owner_id=j.owner_id)
 ORDER BY j.created_at LIMIT 100
);

-- name: SeeyonExtractionTestCalls :many
-- Only inspect complete, paired tool calls belonging to this task. Raw fields
-- stay inside the server-side test2json decoder.
SELECT (u.input->>'command')::text AS command,r.output::text AS output
FROM task_message u JOIN task_message r ON r.task_id=u.task_id AND r.call_id=u.call_id AND r.seq>u.seq
WHERE u.task_id=sqlc.arg(task)::text::uuid AND u.call_id<>'' AND u.type='tool_use' AND r.type='tool_result'
 AND u.tool IN ('Bash','exec_command') AND r.tool=u.tool
 AND r.output_truncated=false AND octet_length(r.output) BETWEEN 1 AND 8192
 AND octet_length(u.input->>'command') BETWEEN 10 AND 512 AND u.input->>'command' LIKE '%go test%'
 AND NOT EXISTS (SELECT 1 FROM task_message duplicate WHERE duplicate.task_id=u.task_id AND duplicate.call_id=u.call_id
  AND duplicate.type IN ('tool_use','tool_result') AND duplicate.id<>u.id AND duplicate.id<>r.id)
ORDER BY r.seq DESC LIMIT 12;

-- name: SeeyonCanContributeExperience :one
SELECT EXISTS(SELECT 1 FROM seeyon_memory_team_issue i WHERE i.task_id=$1
 UNION ALL SELECT 1 FROM seeyon_memory_member_chat c WHERE c.task_id=$1);

-- name: SeeyonConfirmExtractedExperience :exec
UPDATE seeyon_agent_memory SET last_used_at=greatest(last_used_at,sqlc.arg(observed_at)::timestamptz),
 last_confirmed_at=CASE WHEN sqlc.arg(same_lineage)::boolean THEN greatest(last_confirmed_at,sqlc.arg(observed_at)::timestamptz) ELSE last_confirmed_at END
WHERE id=sqlc.arg(id)::text::uuid AND workspace_id=sqlc.arg(workspace)::text::uuid AND NOT deleted
 AND data->>'source_type'='auto_extracted' AND checksum=sqlc.arg(checksum)::text
 AND (last_used_at<sqlc.arg(observed_at)::timestamptz OR (sqlc.arg(same_lineage)::boolean AND (last_confirmed_at IS NULL OR last_confirmed_at<sqlc.arg(observed_at)::timestamptz)));

-- name: SeeyonPruneColdExperiences :execrows
WITH cold AS (
 SELECT m.id FROM seeyon_agent_memory m
 WHERE scope='agent' AND NOT deleted AND data->>'source_type'='auto_extracted'
 AND data->>'load_mode'='on_demand' AND data->>'status' IN ('active','searchable')
 AND NOT coalesce((data->>'manually_edited')::boolean,false) AND coalesce(data->>'edited_by','')=''
 AND greatest(last_used_at,updated_at)<sqlc.arg(cutoff)::timestamptz
 AND NOT EXISTS (
  SELECT 1 FROM seeyon_agent_memory_delivery d
  WHERE d.workspace_id=m.workspace_id AND d.agent_id=m.scope_id AND d.compacted_at IS NULL AND d.delivered_at IS NOT NULL
  AND d.data->'entries' @> jsonb_build_array(jsonb_build_object('id',m.id::text,'scope','agent'))
  AND (d.data->'entries' @> jsonb_build_array(jsonb_build_object('id',m.id::text,'selected',true))
       OR EXISTS(SELECT 1 FROM seeyon_memory_detail_read hit WHERE hit.task_id=d.task_id AND hit.id=m.id::text))
 )
 ORDER BY greatest(last_used_at,updated_at),m.id LIMIT 100 FOR UPDATE SKIP LOCKED
)
DELETE FROM seeyon_agent_memory m USING cold WHERE cold.id=m.id;

-- name: SeeyonRetiredExtraction :one
SELECT EXISTS(SELECT 1 FROM seeyon_agent_memory WHERE workspace_id=sqlc.arg(workspace)::text::uuid
 AND scope='agent' AND scope_id=sqlc.arg(agent)::text::uuid AND deleted AND data->>'updated_by'=sqlc.arg(owner)::text
 AND (id=sqlc.arg(original_id)::text::uuid OR (sqlc.arg(lineage)::text<>'' AND data->>'source_lineage'=sqlc.arg(lineage))));

-- Existing automatic rows predate lineage keys. Recover lineage only from
-- the same source conversation and author, without rewriting the library.
-- name: SeeyonLegacyAutomaticOrigins :many
SELECT m.id::text AS memory_id,t.created_at FROM seeyon_agent_memory m
JOIN agent_task_queue t ON t.id=CASE WHEN m.data->>'source_task_id' ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' THEN (m.data->>'source_task_id')::uuid END
WHERE m.workspace_id=sqlc.arg(workspace)::text::uuid AND m.scope='agent' AND m.scope_id=sqlc.arg(agent)::text::uuid
 AND NOT m.deleted AND m.data->>'source_type'='auto_extracted' AND NOT (m.data ? 'source_observed')
 AND t.agent_id=m.scope_id AND t.workspace_id=m.workspace_id AND t.originator_user_id=sqlc.arg(author)::text::uuid
 AND coalesce(t.issue_id,t.chat_session_id)=sqlc.arg(thread)::text::uuid;

-- name: SeeyonExtractionHasCodeEvidence :one
-- Compare literal identifiers with a paired read result inside PostgreSQL.
-- Never send repository contents or tool output to background inference.
SELECT EXISTS(
 SELECT 1 FROM task_message u JOIN task_message r
 ON r.task_id=u.task_id AND r.call_id=u.call_id AND r.seq>u.seq AND r.type='tool_result' AND r.tool=u.tool
 WHERE u.task_id=sqlc.arg(task)::text::uuid AND u.type='tool_use' AND u.call_id<>''
 AND (lower(u.tool) IN ('read','read_file','grep','search','glob') OR
  (u.tool IN ('Bash','exec_command','bash') AND u.input->>'command' ~ '^(rg|grep|cat|sed|head|tail|git show) ' AND u.input->>'command' !~ '[;&|<>$`]'))
 AND r.output_truncated=false AND octet_length(r.output) BETWEEN 1 AND 65536
 AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg(symbols)::text[]) AS symbol(name) WHERE strpos(r.output,symbol.name)=0)
 AND NOT EXISTS (SELECT 1 FROM task_message d WHERE d.task_id=u.task_id AND d.call_id=u.call_id
   AND d.type IN ('tool_use','tool_result') AND d.id<>u.id AND d.id<>r.id)
);

-- name: SeeyonTeamMemoryViewer :one
-- Bind the task inside both EXISTS arms, as in SeeyonPinExtractionStart.
-- An outer reference under OR can become a hashed scan of all member chats.
SELECT EXISTS(
 SELECT 1 FROM agent_task_queue t
 JOIN agent a ON a.id=t.agent_id AND a.workspace_id=t.workspace_id AND a.runtime_id=t.runtime_id
 JOIN agent_runtime rt ON rt.id=a.runtime_id AND rt.workspace_id=a.workspace_id AND rt.owner_id=a.owner_id
 JOIN member m ON m.workspace_id=t.workspace_id AND m.user_id=t.originator_user_id
 WHERE t.id=sqlc.arg(task)::uuid AND a.id=sqlc.arg(agent)::uuid AND a.workspace_id=sqlc.arg(workspace)::uuid
 AND a.owner_id=sqlc.arg(owner)::uuid AND t.originator_user_id=sqlc.arg(viewer)::uuid
 AND a.owner_id<>m.user_id AND a.permission_mode='public_to' AND t.originator_source='direct_human'
 AND a.kind='user' AND a.archived_at IS NULL AND t.squad_id IS NULL AND t.delegated_from_task_id IS NULL
 AND (EXISTS(SELECT 1 FROM seeyon_memory_member_chat c WHERE c.task_id=sqlc.arg(task)::uuid)
  OR EXISTS(SELECT 1 FROM seeyon_memory_team_issue i WHERE i.task_id=sqlc.arg(task)::uuid))
);

-- name: SeeyonTeamExperiences :many
SELECT data FROM seeyon_agent_memory
WHERE workspace_id=sqlc.arg(workspace)::uuid AND scope='agent' AND scope_id=sqlc.arg(agent)::uuid AND NOT deleted
 AND data->>'updated_by'=sqlc.arg(owner)::text AND data->>'agent_id'=sqlc.arg(agent)::uuid::text
 AND data->>'scope'='agent' AND data->>'kind'='experience' AND data->>'load_mode'='on_demand'
 AND data->>'source_type'='auto_extracted' AND data->>'status' IN ('active','searchable')
 AND data->>'source_basis' IN ('chat_contributor_statement','issue_contributor_statement','accepted_node_finding','issue_code_observation')
 AND coalesce(data->>'project_id','') IN ('',sqlc.arg(project)::text)
 AND coalesce(data->>'edited_by','')='' AND coalesce(data->>'manually_edited','false')='false'
 AND data->>'content'=data->>'source_evidence'
ORDER BY updated_at DESC,id;
