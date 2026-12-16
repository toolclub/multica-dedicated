-- name: GetLDAPBindingBySubject :one
SELECT * FROM ldap_user_binding WHERE directory_id=$1 AND subject_id=$2;

-- name: GetLDAPBinding :one
SELECT * FROM ldap_user_binding WHERE user_id=$1;

-- name: LockLDAPBinding :one
SELECT * FROM ldap_user_binding WHERE user_id=$1 FOR UPDATE;

-- name: CreateLDAPBinding :one
INSERT INTO ldap_user_binding(directory_id,subject_id,user_id,login_name)
VALUES ($1,$2,$3,$4) RETURNING *;

-- name: ActivateLDAPBinding :one
UPDATE ldap_user_binding SET state='active', login_name=$3, checked_at=now()
WHERE user_id=$1 AND epoch=$2 RETURNING *;

-- name: RevokeLDAPBinding :one
UPDATE ldap_user_binding SET state=$2, epoch=gen_random_uuid(), revoked_at=now(), checked_at=now()
WHERE user_id=$1 AND state='active' RETURNING *;

-- name: ListLDAPBindings :many
SELECT * FROM ldap_user_binding WHERE directory_id=$1 AND state='active';

-- name: UpdateLDAPUserProfile :one
UPDATE "user" SET name=$2,email=$3,updated_at=now() WHERE id=$1 RETURNING *;

-- name: FindLDAPEmailConflict :one
SELECT id FROM "user" WHERE lower(email)=lower($1) AND id<>$2 LIMIT 1;

-- name: RevokeLDAPPersonalTokens :exec
UPDATE personal_access_token SET revoked=true WHERE user_id=$1;

-- name: ListLDAPActiveTasks :many
SELECT * FROM agent_task_queue
WHERE status NOT IN ('completed','failed','cancelled')
AND (originator_user_id=$1 OR (originator_user_id IS NULL AND initiator_user_id=$1));

-- name: ListLDAPTasksToCheck :many
SELECT * FROM agent_task_queue WHERE status NOT IN ('completed','failed','cancelled');

-- name: CreateLDAPCredential :exec
INSERT INTO ldap_credential(token_hash,user_id,epoch,expires_at) VALUES ($1,$2,$3,$4);

-- name: GetLDAPCredential :one
SELECT * FROM ldap_credential WHERE token_hash=$1 AND expires_at>now();

-- name: DeleteLDAPCredential :exec
DELETE FROM ldap_credential WHERE token_hash=$1;

-- name: DeleteExpiredLDAPCredentials :exec
DELETE FROM ldap_credential WHERE expires_at<=now();

-- name: RenewLDAPCredential :execrows
UPDATE ldap_credential SET expires_at=GREATEST(expires_at,$2) WHERE token_hash=$1 AND expires_at>now()
AND EXISTS(SELECT 1 FROM ldap_user_binding b WHERE b.user_id=ldap_credential.user_id AND b.epoch=ldap_credential.epoch AND b.state='active');

-- name: RecordLDAPTaskCancellation :one
-- Preserve the terminal security reason after consuming recovery receipts.
-- The COALESCE/NULLIF pair keeps the FIRST writer's story: a precise reason
-- persisted when the server flipped the row (revocation, revoked import)
-- must survive a later generic settlement writing "execution stopped" over
-- it, while a reasonless row accepts whatever this call carries.
UPDATE agent_task_queue
SET error = COALESCE(NULLIF(error, ''), sqlc.arg('error')),
    failure_reason = COALESCE(NULLIF(failure_reason, ''), sqlc.arg('failure_reason'))
WHERE id = sqlc.arg('id') AND status='cancelled' RETURNING *;

-- name: RecordLDAPStopAcknowledgement :exec
UPDATE agent_task_queue SET ldap_stop_ack_at=COALESCE(ldap_stop_ack_at,now())
WHERE id=$1 AND status='cancelled';
