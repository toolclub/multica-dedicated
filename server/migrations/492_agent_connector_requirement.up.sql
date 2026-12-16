-- Which external systems an agent needs, declared by the agent owner.
-- Requirement carries no secret: the credential is resolved per-invoker at
-- dispatch. shared_fallback opts this agent into the workspace service
-- account for the connector when the invoker has no personal credential.
CREATE TABLE agent_connector_requirement (
    agent_id UUID NOT NULL,
    connector_identity TEXT NOT NULL,
    mode TEXT NOT NULL DEFAULT 'required' CHECK (mode IN ('required', 'optional')),
    shared_fallback BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_id, connector_identity)
);
