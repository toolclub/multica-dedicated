-- A managed node waits on graph predecessors. Stage numbers on the same
-- parent are for display and must not add implicit dependencies. An explicit
-- blocker remains visible and removable even when its stage also precedes us.
CREATE OR REPLACE VIEW effective_issue_blocker AS
WITH stage_pairs AS NOT MATERIALIZED (
    SELECT i.workspace_id, i.id AS issue_id, s.id AS blocker_issue_id
    FROM issue i
    JOIN issue s ON s.workspace_id = i.workspace_id
                AND s.parent_issue_id = i.parent_issue_id
                AND s.stage < i.stage
    WHERE i.parent_issue_id IS NOT NULL
      AND NOT EXISTS (
          SELECT 1 FROM seeyon_workflow_node n
          WHERE n.workspace_id = i.workspace_id AND n.issue_id = i.id
            AND n.state NOT IN ('retired', 'released')
      )
)
SELECT b.workspace_id, b.issue_id, b.blocker_issue_id, 'manual'::text AS via
FROM issue_blocker b
WHERE NOT EXISTS (
    SELECT 1 FROM stage_pairs p
    WHERE p.workspace_id = b.workspace_id AND p.issue_id = b.issue_id
      AND p.blocker_issue_id = b.blocker_issue_id
)
UNION ALL
SELECT workspace_id, issue_id, blocker_issue_id, 'stage'::text AS via
FROM stage_pairs;
