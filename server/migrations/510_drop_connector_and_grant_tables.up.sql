-- Drop the connector-model and grant-model tables replaced by personal
-- variables + agent_workspace_share. Old data is deliberately NOT migrated
-- (user decision): members re-enter their variables, publishers re-share.
-- by AI.Coding
DROP TABLE IF EXISTS agent_connector_requirement;
DROP TABLE IF EXISTS workspace_connector_service_account;
DROP TABLE IF EXISTS workspace_connector_mapping;
DROP TABLE IF EXISTS agent_import_revision;
DROP TABLE IF EXISTS agent_workspace_grant;
DROP TABLE IF EXISTS agent_workspace_runtime;
DROP TABLE IF EXISTS task_connector_credential_use;
DROP TABLE IF EXISTS user_connector_credential;
