-- AIHUB-74 option A′: zero-growth human-wait accumulators on `issue`.
--
-- The Flow dashboard answers "how long does a requirement wait for a human to
-- confirm (issue in `in_review`) or unblock (issue in `blocked`)". An event
-- table would add one row per status change and grow without bound; this
-- instead keeps a fixed set of columns per issue, maintained by a trigger on
-- status transitions:
--
--   <status>_at         when the issue entered the status (NULL if not in it)
--   <status>_seconds    accumulated completed time spent in the status
--   <status>_ended_at   when the issue most recently LEFT the status
--
-- Row count never changes (a few columns per existing issue); the dashboard
-- reads SUM(<status>_seconds) over issues whose <status>_ended_at falls in the
-- window. Accepted trade-off: no per-episode history, so an issue with several
-- review rounds attributes its whole accumulated wait to its most recent leave
-- day (see the Flow tab copy).
--
-- `updated_at` cannot substitute for `<status>_ended_at`: it is bumped by
-- comments and ordinary edits, so it does not mark a status change.

SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue
    ADD COLUMN IF NOT EXISTS in_review_at       TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS in_review_seconds  BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS in_review_ended_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS blocked_at         TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS blocked_seconds    BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS blocked_ended_at   TIMESTAMPTZ;

CREATE OR REPLACE FUNCTION track_issue_wait_accumulators()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    -- in_review: accumulate the completed episode on leave, anchor on entry.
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

    -- blocked: same shape.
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

CREATE TRIGGER trg_issue_wait_accumulators
    BEFORE UPDATE OF status ON issue
    FOR EACH ROW
    WHEN (OLD.status IS DISTINCT FROM NEW.status)
    EXECUTE FUNCTION track_issue_wait_accumulators();

-- Best-effort backfill for issues parked in a tracked status at deploy time:
-- we do not know when they entered, so anchor at `updated_at` (for an issue
-- sitting in review that is usually the transition that put it there). Only
-- the (small) set of currently-parked rows is touched. Historical completed
-- episodes are NOT reconstructed — accumulation starts at deploy.
UPDATE issue SET in_review_at = updated_at
 WHERE status = 'in_review' AND in_review_at IS NULL;
UPDATE issue SET blocked_at = updated_at
 WHERE status = 'blocked' AND blocked_at IS NULL;
