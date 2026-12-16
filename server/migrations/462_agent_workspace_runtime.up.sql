-- Per-(global agent, workspace) runtime binding (Seeyon customization).
--
-- A global agent (agent.is_global) runs, in each workspace, on the runtime that
-- workspace chose. This table is that choice. Absence of a row means "no runtime
-- specified yet" for that workspace, which blocks dispatch until an admin binds
-- one.
--
-- No foreign keys by design (repo rule): agent_id is cleaned up when the agent
-- is hard-deleted and workspace_id when the workspace is deleted, both in the
-- application layer. runtime_id is cleaned up when a runtime is deleted.
--
-- No inline PRIMARY KEY: the repo builds indexes on new tables with
-- CREATE [UNIQUE] INDEX CONCURRENTLY in their own single-statement migrations
-- (463 adopts the id index as the primary key, 464 adds the dedup index).
CREATE TABLE agent_workspace_runtime (
    id           UUID NOT NULL DEFAULT gen_random_uuid(),
    agent_id     UUID NOT NULL,
    workspace_id UUID NOT NULL,
    runtime_id   UUID NOT NULL,
    created_by   UUID,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE agent_workspace_runtime IS
    'Which runtime a global agent uses in a given workspace. Absent row = runtime not specified yet for that workspace.';

COMMENT ON COLUMN agent_workspace_runtime.created_by IS
    'Member who bound the runtime in this workspace; informational only, no FK.';
