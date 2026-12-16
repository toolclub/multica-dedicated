CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ldap_credential_token_idx ON ldap_credential(token_hash);
