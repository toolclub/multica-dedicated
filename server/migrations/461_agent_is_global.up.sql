-- Global agents (Seeyon customization): one row visible to every workspace.
--
-- A global agent keeps workspace_id = its origin workspace (the row stays a
-- normal agent for that workspace) and is additionally listed/usable from every
-- other workspace. Its runtime is NOT agent.runtime_id outside the origin
-- workspace: each workspace binds its own runtime through
-- agent_workspace_runtime, so a shared agent runs on the machine each workspace
-- chose (default: unbound until someone binds one).
--
-- Default false keeps every existing agent strictly workspace-scoped.
ALTER TABLE agent
    ADD COLUMN is_global BOOLEAN NOT NULL DEFAULT false;

COMMENT ON COLUMN agent.is_global IS
    'Visible and invocable from every workspace. Runtime outside the origin workspace comes from agent_workspace_runtime, not runtime_id. Default false.';
