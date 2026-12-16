-- Seeyon-only. Policy switch recovery for issue wakeup rules.
--
-- A workspace policy of deny (or a failed policy/share read, which fails
-- closed) disables the wakeup rules of shared agents; switching the policy
-- back to allow must restore exactly those rules. The dispatcher records why
-- it disabled a rule in issue_wakeup.disabled_reason, so only the two policy
-- reasons are restored here: 'forbidden' (the originator left, the share was
-- revoked, ...) and NULL (a person turned the rule off) stay off (WK-4).

-- name: LockWorkspaceForPolicySwitch :one
-- Serializes concurrent policy switches and makes the previous policy read in
-- the same transaction observe the latest committed settings.
SELECT id FROM workspace WHERE id = @id FOR UPDATE;

-- name: ReenablePolicyDisabledWakeups :execrows
-- Restores the rules this workspace's policy disabled and returns how many.
-- last_error is cleared too: it only described the policy denial.
UPDATE issue_wakeup SET
    enabled = true,
    disabled_at = NULL,
    disabled_reason = NULL,
    last_error = NULL,
    updated_at = clock_timestamp()
WHERE workspace_id = @workspace_id
  AND enabled = false
  AND disabled_reason IN ('policy_denied', 'policy_unavailable');
