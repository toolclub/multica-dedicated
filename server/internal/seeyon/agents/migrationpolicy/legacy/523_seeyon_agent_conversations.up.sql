CREATE TABLE IF NOT EXISTS seeyon_agent_conversation (
 operation_id uuid NOT NULL,
 attempt integer NOT NULL,
 owner_id uuid NOT NULL,
 workspace_id uuid NOT NULL,
 session_id uuid NOT NULL,
 executor_id uuid NOT NULL,
 runtime_id uuid NOT NULL,
 task_id uuid,
 state text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO seeyon_agent_conversation(operation_id,attempt,owner_id,workspace_id,session_id,executor_id,runtime_id,task_id,state,created_at)
SELECT o.id,COALESCE((o.data->>'attempt')::integer,0),o.owner_id,o.workspace_id,(o.data->>'session_id')::uuid,(o.data->'context'->>'executor_id')::uuid,(o.data->'selection'->>'runtime_id')::uuid,NULLIF(o.data->>'task_id','')::uuid,o.state,o.created_at
FROM seeyon_agent_operation o WHERE COALESCE(o.data->>'session_id','')<>'' AND COALESCE(o.data->'context'->>'executor_id','')<>'' AND NOT EXISTS(SELECT 1 FROM seeyon_agent_conversation h WHERE h.operation_id=o.id AND h.attempt=COALESCE((o.data->>'attempt')::integer,0));
-- Earlier dedicated carriers encode operation and attempt in an authoritative
-- system key. Do not infer historical sessions from their editable title.
INSERT INTO seeyon_agent_conversation(operation_id,attempt,owner_id,workspace_id,session_id,executor_id,runtime_id,task_id,state,created_at)
SELECT DISTINCT ON (o.id,split_part(a.system_key,':',4)::integer) o.id,split_part(a.system_key,':',4)::integer,o.owner_id,o.workspace_id,c.id,a.id,c.runtime_id,NULL,'historical',c.created_at
FROM seeyon_agent_operation o JOIN agent a ON a.system_key LIKE 'agent_builder:seeyon:'||o.id::text||':%' JOIN chat_session c ON c.agent_id=a.id AND c.creator_id=o.owner_id AND c.workspace_id=o.workspace_id
WHERE split_part(a.system_key,':',4)~'^[0-9]+$' AND c.runtime_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM seeyon_agent_conversation h WHERE h.operation_id=o.id AND h.attempt=split_part(a.system_key,':',4)::integer)
ORDER BY o.id,split_part(a.system_key,':',4)::integer,c.created_at;
