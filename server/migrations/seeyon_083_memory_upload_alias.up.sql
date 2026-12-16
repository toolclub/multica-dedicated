CREATE TABLE seeyon_memory_upload_alias (
 workspace_id text NOT NULL, owner_id text NOT NULL, agent_id text NOT NULL,
 request_id text NOT NULL, canonical_request text NOT NULL,
 PRIMARY KEY (workspace_id, owner_id, agent_id, request_id)
);
