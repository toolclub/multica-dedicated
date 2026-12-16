-- Tasks spawned from a cross-workspace import reference the grant they ran
-- under (by AI.Coding). Nullable: ordinary tasks carry no grant.
ALTER TABLE agent_task_queue ADD COLUMN grant_id UUID;
COMMENT ON COLUMN agent_task_queue.grant_id IS
    'agent_workspace_grant id when this task runs an imported (shared) agent; NULL for ordinary tasks.';
