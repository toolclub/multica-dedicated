-- Existing consumers may keep these inputs across consecutive node-only reworks.
ALTER TABLE seeyon_workflow_node ADD COLUMN IF NOT EXISTS retained_from_round integer NOT NULL DEFAULT 0;
