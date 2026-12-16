-- Cross-workspace sharing (spec: simplified sharing).
--
-- One row = "this agent is available in that workspace". There is NO copy:
-- the agent keeps its single definition row and its own runtime, so the
-- receiving workspace is read-only by construction. `is_global` on agent
-- remains the "available everywhere" switch; this table is the targeted one.
-- by AI.Coding
CREATE TABLE agent_workspace_share (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    agent_id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
