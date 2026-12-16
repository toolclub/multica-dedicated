CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS seeyon_workflow_node_unique ON seeyon_workflow_node(workspace_id,document_id,node_id);
