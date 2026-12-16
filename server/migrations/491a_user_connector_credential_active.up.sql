-- One active credential per (user, connector); revoked rows stay for audit.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_user_connector_credential_active
    ON user_connector_credential(user_id, connector_identity) WHERE status = 'active';
