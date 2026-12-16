DROP TRIGGER IF EXISTS trg_issue_wait_accumulators ON issue;
DROP FUNCTION IF EXISTS track_issue_wait_accumulators();

ALTER TABLE issue
    DROP COLUMN IF EXISTS in_review_at,
    DROP COLUMN IF EXISTS in_review_seconds,
    DROP COLUMN IF EXISTS in_review_ended_at,
    DROP COLUMN IF EXISTS blocked_at,
    DROP COLUMN IF EXISTS blocked_seconds,
    DROP COLUMN IF EXISTS blocked_ended_at;
