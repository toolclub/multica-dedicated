-- Losers are archived AND detached from the grant: the unique index in 500
-- covers all rows with source_grant_id (no archived_at predicate), so merely
-- archiving duplicates would make 500 fail with a unique violation — exactly
-- in the situation it exists to cure (review N3).
UPDATE agent a
SET archived_at = now(), updated_at = now(), source_grant_id = NULL
WHERE a.source_grant_id IS NOT NULL
  AND EXISTS (
      SELECT 1 FROM agent b
      WHERE b.source_grant_id = a.source_grant_id
        AND b.created_at < a.created_at
  );