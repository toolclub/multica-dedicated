-- Rollback: remove the disable-reason marker. The old dispatcher leaves the
-- column unset, which reads as "other disable" exactly as before this change.
ALTER TABLE issue_wakeup DROP COLUMN IF EXISTS disabled_reason;
