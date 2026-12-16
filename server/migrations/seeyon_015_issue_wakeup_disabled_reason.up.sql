-- Seeyon-only. Why an issue wakeup rule was disabled.
--
-- The dispatcher disables a rule when a dispatch-time authorization fails, but
-- without a reason the platform cannot tell a policy-caused disable from a
-- manual one (or from "the originator left"). Only the two policy reasons may
-- be restored when the workspace policy switches back to allow (WK-1..WK-4).
--
-- NULL means "any other disable, including a person turning the rule off";
-- existing rows are already in that state, so no backfill is needed.
ALTER TABLE issue_wakeup ADD COLUMN IF NOT EXISTS disabled_reason TEXT;
