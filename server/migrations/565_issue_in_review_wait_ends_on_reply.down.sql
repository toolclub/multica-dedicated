DROP TRIGGER IF EXISTS trg_close_in_review_wait_on_member_comment ON comment;
DROP FUNCTION IF EXISTS close_in_review_wait_on_member_comment();

-- Restore the migration-564 body: `*_ended_at` written unconditionally on leave.
CREATE OR REPLACE FUNCTION track_issue_wait_accumulators()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.status = 'in_review' AND NEW.status <> 'in_review' THEN
        IF OLD.in_review_at IS NOT NULL THEN
            NEW.in_review_seconds := OLD.in_review_seconds
                + GREATEST(EXTRACT(EPOCH FROM (clock_timestamp() - OLD.in_review_at))::bigint, 0);
        END IF;
        NEW.in_review_at := NULL;
        NEW.in_review_ended_at := clock_timestamp();
    ELSIF NEW.status = 'in_review' AND OLD.status <> 'in_review' THEN
        NEW.in_review_at := clock_timestamp();
    END IF;

    IF OLD.status = 'blocked' AND NEW.status <> 'blocked' THEN
        IF OLD.blocked_at IS NOT NULL THEN
            NEW.blocked_seconds := OLD.blocked_seconds
                + GREATEST(EXTRACT(EPOCH FROM (clock_timestamp() - OLD.blocked_at))::bigint, 0);
        END IF;
        NEW.blocked_at := NULL;
        NEW.blocked_ended_at := clock_timestamp();
    ELSIF NEW.status = 'blocked' AND OLD.status <> 'blocked' THEN
        NEW.blocked_at := clock_timestamp();
    END IF;

    RETURN NEW;
END;
$$;
