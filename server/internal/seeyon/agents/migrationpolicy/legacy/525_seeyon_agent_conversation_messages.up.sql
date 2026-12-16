CREATE TABLE IF NOT EXISTS seeyon_agent_conversation_message (
 operation_id uuid NOT NULL,
 attempt integer NOT NULL,
 request_key uuid NOT NULL,
 session_id uuid NOT NULL,
 task_id uuid NOT NULL,
 message_id uuid NOT NULL,
 content_hash text NOT NULL,
 queued boolean NOT NULL,
 response_only boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now()
);
