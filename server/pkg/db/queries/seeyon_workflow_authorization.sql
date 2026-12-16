-- name: SeeyonAuthorizeWorkflowExecution :one
UPDATE seeyon_workflow_execution
SET confirmed_by=sqlc.arg(user_id),credential_sharing_confirmed=sqlc.arg(consent)::boolean,
 reason=CASE WHEN reason IN ('workflow_originator_required','workflow_originator_unavailable','credential_sharing_confirmation_required') THEN '' ELSE reason END,
 version=version+1,updated_at=now()
WHERE workspace_id=sqlc.arg(workspace_id) AND document_id=sqlc.arg(document_id) RETURNING *;

-- name: SeeyonReauthorizeWorkflowOperations :exec
UPDATE seeyon_workflow_operation
SET payload=jsonb_set(jsonb_set(payload,'{originator_id}',to_jsonb(sqlc.arg(user_id)::uuid)),'{credential_sharing_confirmed}',to_jsonb(sqlc.arg(consent)::boolean)),
 state=CASE WHEN state<>'working' AND error IN ('workflow_originator_required','workflow_originator_unavailable','credential_sharing_confirmation_required') THEN 'pending' ELSE state END,
 lease_until=CASE WHEN state<>'working' AND error IN ('workflow_originator_required','workflow_originator_unavailable','credential_sharing_confirmation_required') THEN NULL ELSE lease_until END,
 error=CASE WHEN state<>'working' AND error IN ('workflow_originator_required','workflow_originator_unavailable','credential_sharing_confirmation_required') THEN '' ELSE error END,
 updated_at=now()
WHERE workspace_id=sqlc.arg(workspace_id) AND document_id=sqlc.arg(document_id)
 AND ((kind IN ('create','create_parent','start','review_notify','reopen_parent') AND state IN ('pending','failed','abandoned'))
  OR (kind='accept' AND payload->>'originator_id'=sqlc.arg(previous_user_id)::uuid::text AND state IN ('pending','failed','abandoned','working')));

-- name: SeeyonReauthorizeClaimedWorkflowOperation :exec
UPDATE seeyon_workflow_operation
SET payload=jsonb_set(jsonb_set(payload,'{originator_id}',to_jsonb(sqlc.arg(user_id)::uuid)),'{credential_sharing_confirmed}',to_jsonb(sqlc.arg(consent)::boolean)),updated_at=now()
WHERE workspace_id=sqlc.arg(workspace_id) AND document_id=sqlc.arg(document_id)
 AND operation_key=sqlc.arg(operation_key) AND state='working' AND attempts=sqlc.arg(attempts)
 AND kind IN ('create','create_parent','start','review_notify','reopen_parent');
