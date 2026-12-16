-- Concurrent accepts of the same grant used to race GetShadowAgentByGrant
-- misses into duplicate shadow rows (review ⚠). Enforce one shadow per grant;
-- existing duplicates (if any) collapse to the oldest row being kept and the
-- rest archived — safe because shadows are mirrors of the same snapshot.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_agent_source_grant
    ON agent(source_grant_id) WHERE source_grant_id IS NOT NULL;
