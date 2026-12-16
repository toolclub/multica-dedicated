CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_workflow_operation_state ON seeyon_workflow_operation(workspace_id,document_id,state);
