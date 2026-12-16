-- Personal variables (spec: personal-variable credentials). by AI.Coding

-- name: CreateUserVariable :one
-- Upsert on (user_id, name): saving an existing name overwrites the value in
-- place (spec C-5). A previously revoked row is brought back to active.
INSERT INTO user_variable (user_id, name, ciphertext, hint, expires_at, created_by)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id, name) WHERE status = 'active'
DO UPDATE SET ciphertext = EXCLUDED.ciphertext,
              hint = EXCLUDED.hint,
              expires_at = EXCLUDED.expires_at,
              created_by = EXCLUDED.created_by,
              version = user_variable.version + 1,
              updated_at = now()
RETURNING *;

-- name: RevokeUserVariable :execrows
UPDATE user_variable
SET status = 'revoked', updated_at = now()
WHERE user_id = $1 AND name = $2 AND status = 'active';

-- name: GetActiveUserVariable :one
SELECT * FROM user_variable
WHERE user_id = $1 AND name = $2 AND status = 'active'
ORDER BY version DESC LIMIT 1;

-- name: ListUserVariables :many
-- Only the member's current variables; a revoked name disappears from the
-- list. Expiry is reported by the service as a derived status.
SELECT * FROM user_variable
WHERE user_id = $1 AND status = 'active' ORDER BY name;

-- name: ListActiveUserVariablesByNames :many
-- Batch resolution for a dispatch: only the names the agent actually
-- references (spec C-9) come back, so an unreferenced value never reaches
-- the task.
SELECT * FROM user_variable
WHERE user_id = $1 AND status = 'active' AND name = ANY(sqlc.arg('names')::text[]);

-- name: TouchUserVariable :exec
UPDATE user_variable SET last_used_at = now() WHERE id = $1;

-- name: DeleteUserVariablesByUser :exec
-- Account-level cleanup; variables are personal, not workspace-scoped.
DELETE FROM user_variable WHERE user_id = $1;

-- name: RecordTaskVariableUse :exec
INSERT INTO task_variable_use(task_id, name, user_id, variable_id)
VALUES ($1, $2, $3, $4);

-- name: ListTaskVariableUses :many
-- Audit rows a task already recorded. An automatic retry inherits the parent's
-- sealed overlay, and reusing these rows keeps the child's audit names and
-- variable ids exactly what the parent actually injected (spec AU-1).
SELECT * FROM task_variable_use WHERE task_id = $1 ORDER BY name;

-- name: ListUserVariableIDsByNames :many
-- Name→id resolution for retry audit inheritance when the parent predates
-- task_variable_use (its overlay still names what it injected). A revoked
-- version stays in user_variable and still identifies the value the parent
-- used, so the active row only wins when one exists.
SELECT DISTINCT ON (name) id, name FROM user_variable
WHERE user_id = $1 AND name = ANY(@names::text[])
ORDER BY name, (status = 'active') DESC, version DESC;

-- name: InsertUserVariableReveal :exec
-- Audit: the owner revealed this variable's plaintext (who, which name, when).
INSERT INTO user_variable_reveal (user_id, name) VALUES ($1, $2);
