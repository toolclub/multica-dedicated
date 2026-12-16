-- Shadow agents for cross-workspace imports (by AI.Coding): accepting a
-- grant materializes the shared agent inside B's workspace as a normal agent
-- row whose definition resolves from the grant's pinned snapshot. No foreign
-- keys per repo convention.
ALTER TABLE agent ADD COLUMN source_grant_id UUID;
COMMENT ON COLUMN agent.source_grant_id IS
    'agent_workspace_grant id when this row is a shadow (imported) agent; NULL for ordinary agents. Definition fields are mirrors of the pinned snapshot and are read-only.';
ALTER TABLE agent_workspace_grant ADD COLUMN grantee_runtime_id UUID;
COMMENT ON COLUMN agent_workspace_grant.grantee_runtime_id IS
    'the runtime in the grantee workspace that accepted imports dispatch on; NULL until B accepts with a runtime chosen or discovered.';
