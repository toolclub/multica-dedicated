-- AIHUB-74 follow-up: end the confirmation wait at the user's RESPONSE.
--
-- Definition the user wants: once an AI task has run and confirmation is
-- required (the issue is `in_review`), the wait runs from delivery until the
-- user EITHER replies OR changes the status — whichever comes first.
--
-- Migration 564 closed the episode only on a status change, so a member reply
-- that left the status untouched kept the wait running (until the next agent
-- run eventually flipped the status). This migration:
--
--   1. closes the `in_review` episode on a member comment (author_type =
--      'member'), and
--   2. guards the status-leave branch so that a LATER status change cannot
--      overwrite the `in_review_ended_at` a reply already recorded — which
--      would re-attribute the wait to the wrong day.
--
-- `blocked` deliberately keeps ending on a status change only: its semantic is
-- an external dependency, which a comment does not necessarily resolve.

SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

CREATE OR REPLACE FUNCTION track_issue_wait_accumulators()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    -- in_review: accumulate the completed episode on leave, anchor on entry.
    -- The ended_at write is inside the `at IS NOT NULL` guard so a leave that
    -- follows an already-closed episode (a member reply closed it) is a no-op.
    IF OLD.status = 'in_review' AND NEW.status <> 'in_review' THEN
        IF OLD.in_review_at IS NOT NULL THEN
            NEW.in_review_seconds := OLD.in_review_seconds
                + GREATEST(EXTRACT(EPOCH FROM (clock_timestamp() - OLD.in_review_at))::bigint, 0);
            NEW.in_review_at := NULL;
            NEW.in_review_ended_at := clock_timestamp();
        END IF;
    ELSIF NEW.status = 'in_review' AND OLD.status <> 'in_review' THEN
        NEW.in_review_at := clock_timestamp();
    END IF;

    -- blocked: same shape, status-change only.
    IF OLD.status = 'blocked' AND NEW.status <> 'blocked' THEN
        IF OLD.blocked_at IS NOT NULL THEN
            NEW.blocked_seconds := OLD.blocked_seconds
                + GREATEST(EXTRACT(EPOCH FROM (clock_timestamp() - OLD.blocked_at))::bigint, 0);
            NEW.blocked_at := NULL;
            NEW.blocked_ended_at := clock_timestamp();
        END IF;
    ELSIF NEW.status = 'blocked' AND OLD.status <> 'blocked' THEN
        NEW.blocked_at := clock_timestamp();
    END IF;

    RETURN NEW;
END;
$$;

-- A member reply ends the open `in_review` confirmation wait. Only member
-- comments count (agent / system / status_change comments do not), and only
-- while an episode is actually open (`in_review_at IS NOT NULL`), so a second
-- reply cannot double-count.
CREATE OR REPLACE FUNCTION close_in_review_wait_on_member_comment()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.author_type = 'member' THEN
        UPDATE issue
           SET in_review_seconds = in_review_seconds
                 + GREATEST(EXTRACT(EPOCH FROM (clock_timestamp() - in_review_at))::bigint, 0),
               in_review_at = NULL,
               in_review_ended_at = clock_timestamp()
         WHERE id = NEW.issue_id
           AND status = 'in_review'
           AND in_review_at IS NOT NULL;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER trg_close_in_review_wait_on_member_comment
    AFTER INSERT ON comment
    FOR EACH ROW
    EXECUTE FUNCTION close_in_review_wait_on_member_comment();
