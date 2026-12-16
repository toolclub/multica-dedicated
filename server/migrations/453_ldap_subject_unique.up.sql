CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ldap_user_binding_subject_idx ON ldap_user_binding(directory_id,subject_id);
