-- name: SeeyonPlazaConversationRecord :exec
INSERT INTO seeyon_agent_conversation(operation_id,attempt,owner_id,workspace_id,session_id,executor_id,runtime_id,task_id,state)
SELECT sqlc.arg(operation_id)::text::uuid,sqlc.arg(attempt)::bigint,sqlc.arg(owner_id)::text::uuid,sqlc.arg(workspace_id)::text::uuid,sqlc.arg(session_id)::text::uuid,sqlc.arg(executor_id)::text::uuid,sqlc.arg(runtime_id)::text::uuid,NULLIF(sqlc.arg(task_id)::text,'')::uuid,sqlc.arg(state)::text
FROM seeyon_agent_operation o
WHERE o.id=sqlc.arg(operation_id)::text::uuid AND COALESCE((o.data->>'attempt')::integer,0)=sqlc.arg(attempt)::bigint AND NULLIF(o.data->>'session_id','')::uuid=sqlc.arg(session_id)::text::uuid AND COALESCE(o.data->>'task_id','')=sqlc.arg(task_id)::text
ON CONFLICT(operation_id,attempt)
DO UPDATE SET task_id=EXCLUDED.task_id,state=EXCLUDED.state,updated_at=now()
WHERE seeyon_agent_conversation.session_id=EXCLUDED.session_id AND seeyon_agent_conversation.executor_id=EXCLUDED.executor_id;

-- name: SeeyonPlazaConversationList :many
SELECT h.attempt,h.session_id::text AS session_id,COALESCE((SELECT m.task_id::text
FROM seeyon_agent_conversation_message m
WHERE m.operation_id=h.operation_id AND m.attempt=h.attempt
ORDER BY m.created_at DESC,m.task_id DESC LIMIT 1),h.task_id::text,'')::text AS task_id,h.state,h.created_at,c.status AS session_status,(a.archived_at IS NOT NULL)::bool AS archived,COALESCE(a.runtime_id::text,'')::text AS bound_runtime
FROM seeyon_agent_conversation h
JOIN chat_session c ON c.id=h.session_id AND c.creator_id=h.owner_id AND c.workspace_id=h.workspace_id
JOIN agent a ON a.id=h.executor_id
WHERE h.operation_id=sqlc.arg(operation_id)::text::uuid AND h.owner_id=sqlc.arg(owner_id)::text::uuid AND h.workspace_id=sqlc.arg(workspace_id)::text::uuid
ORDER BY h.attempt,h.created_at;

-- name: SeeyonPlazaConversationLockOwned :one
SELECT data,state
FROM seeyon_agent_operation
WHERE id=sqlc.arg(operation_id)::text::uuid AND owner_id=sqlc.arg(owner_id)::text::uuid AND workspace_id=sqlc.arg(workspace_id)::text::uuid FOR UPDATE;

-- name: SeeyonPlazaConversationReplay :one
SELECT message_id::text,task_id::text,session_id::text,attempt,queued,response_only,created_at,content_hash
FROM seeyon_agent_conversation_message
WHERE operation_id=sqlc.arg(operation_id)::text::uuid AND attempt=sqlc.arg(attempt)::bigint AND request_key=sqlc.arg(request_key)::text::uuid;

-- name: SeeyonPlazaConversationAdmit :exec
INSERT INTO seeyon_agent_conversation_message(operation_id,attempt,request_key,session_id,task_id,message_id,content_hash,queued,response_only,created_at)
VALUES(sqlc.arg(operation_id)::text::uuid,sqlc.arg(attempt)::bigint,sqlc.arg(request_key)::text::uuid,sqlc.arg(session_id)::text::uuid,sqlc.arg(task_id)::text::uuid,sqlc.arg(message_id)::text::uuid,sqlc.arg(content_hash)::text,sqlc.arg(queued)::bool,sqlc.arg(response_only)::bool,sqlc.arg(created_at)::timestamptz);

-- name: SeeyonPlazaConversationFind :one
SELECT operation_id::text,attempt
FROM seeyon_agent_conversation
WHERE session_id=sqlc.arg(session_id)::text::uuid AND executor_id=sqlc.arg(executor_id)::text::uuid
ORDER BY attempt DESC LIMIT 1;

-- name: SeeyonPlazaConversationFindLegacy :one
SELECT id::text,COALESCE((data->>'attempt')::integer,0)::int AS attempt
FROM seeyon_agent_operation
WHERE data->>'session_id'=sqlc.arg(session_id)::text AND data->'context'->>'executor_id'=sqlc.arg(executor_id)::text LIMIT 1;

-- name: SeeyonPlazaConversationLock :one
SELECT data,state
FROM seeyon_agent_operation
WHERE id=sqlc.arg(operation_id)::text::uuid FOR UPDATE;

-- name: SeeyonPlazaConversationInitialTask :one
SELECT EXISTS(SELECT 1
FROM agent_task_queue t
JOIN chat_message m ON m.task_id=t.id
WHERE t.id=sqlc.arg(task_id)::text::uuid AND t.chat_session_id=sqlc.arg(session_id)::text::uuid AND t.agent_id=sqlc.arg(executor_id)::text::uuid AND t.runtime_id=sqlc.arg(runtime_id)::text::uuid AND t.originator_user_id=sqlc.arg(owner_id)::text::uuid AND t.status IN('queued','dispatched','running') AND m.role='user' AND m.content=sqlc.arg(prompt)::text);

-- name: SeeyonPlazaConversationBindTask :exec
UPDATE seeyon_agent_operation SET data=sqlc.arg(data)::jsonb,updated_at=now()
WHERE id=sqlc.arg(operation_id)::text::uuid;

-- name: SeeyonPlazaConversationAdmittedTask :one
SELECT m.response_only
FROM seeyon_agent_conversation_message m
JOIN agent_task_queue t ON t.id=m.task_id
JOIN chat_session c ON c.id=m.session_id
WHERE m.operation_id=sqlc.arg(operation_id)::text::uuid AND m.attempt=sqlc.arg(attempt)::bigint AND m.task_id=sqlc.arg(task_id)::text::uuid AND m.session_id=sqlc.arg(session_id)::text::uuid AND t.agent_id=sqlc.arg(executor_id)::text::uuid AND t.runtime_id=sqlc.arg(runtime_id)::text::uuid AND t.originator_user_id=sqlc.arg(owner_id)::text::uuid AND c.creator_id=sqlc.arg(owner_id)::text::uuid AND c.workspace_id=sqlc.arg(workspace_id)::text::uuid AND t.status IN('queued','dispatched','running');

-- name: SeeyonPlazaConversationTaskStopped :one
SELECT status,(dispatched_at IS NULL OR ldap_stop_ack_at IS NOT NULL OR status IN('completed','failed'))::bool AS stopped
FROM agent_task_queue
WHERE id=sqlc.arg(task_id)::text::uuid;

-- name: SeeyonPlazaConversationHasPending :one
SELECT EXISTS(SELECT 1
FROM seeyon_agent_conversation_message m
JOIN agent_task_queue t ON t.id=m.task_id
WHERE m.operation_id=sqlc.arg(operation_id)::text::uuid AND m.attempt=sqlc.arg(attempt)::bigint AND m.session_id=sqlc.arg(session_id)::text::uuid AND NOT m.response_only AND t.id::text<>sqlc.arg(task_id)::text AND t.status IN('queued','dispatched','running'));
