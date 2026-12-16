-- name: SeeyonPlazaHostPendingTasks :many
SELECT id::text
FROM agent_task_queue
WHERE chat_session_id=sqlc.arg(session_id)::text::uuid AND agent_id=sqlc.arg(executor_id)::text::uuid AND originator_user_id=sqlc.arg(owner_id)::text::uuid AND status IN('queued','dispatched','running');

-- name: SeeyonPlazaHostCancel :exec
UPDATE seeyon_agent_operation SET state='cancelled',data=sqlc.arg(data)::jsonb,secret_ciphertext=NULL,secret_expires_at=NULL,updated_at=now()
WHERE id=sqlc.arg(operation_id)::text::uuid;

-- name: SeeyonPlazaHostLockRegistration :one
SELECT state,data
FROM seeyon_agent_operation
WHERE id=sqlc.arg(operation_id)::text::uuid AND owner_id=sqlc.arg(owner_id)::text::uuid FOR UPDATE;

-- name: SeeyonPlazaHostUpdateInstallation :exec
UPDATE seeyon_agent_installation SET operation_id=sqlc.arg(operation_id)::text::uuid,release_id=sqlc.arg(release_id)::text::uuid,package_sha256=sqlc.arg(package_sha256)::text
WHERE agent_id=sqlc.arg(agent_id)::text::uuid;

-- name: SeeyonPlazaHostInstall :exec
INSERT INTO seeyon_agent_installation (agent_id,operation_id,owner_id,workspace_id,runtime_id,daemon_id,local_root,release_id,package_sha256)
VALUES(sqlc.arg(agent_id)::text::uuid,sqlc.arg(operation_id)::text::uuid,sqlc.arg(owner_id)::text::uuid,sqlc.arg(workspace_id)::text::uuid,sqlc.arg(runtime_id)::text::uuid,sqlc.arg(daemon_id)::text,sqlc.arg(local_root)::text,sqlc.arg(release_id)::text::uuid,sqlc.arg(package_sha256)::text);

-- name: SeeyonPlazaHostComplete :exec
UPDATE seeyon_agent_operation SET state='completed',data=sqlc.arg(data)::jsonb,updated_at=now(),secret_ciphertext=NULL,secret_expires_at=NULL
WHERE id=sqlc.arg(operation_id)::text::uuid;
