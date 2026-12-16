-- One active shared account per (workspace, connector identity).
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_ws_service_account_active
    ON workspace_connector_service_account(workspace_id, connector_identity)
    WHERE status = 'active';
