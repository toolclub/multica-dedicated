CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS seeyon_workflow_node_issue ON seeyon_workflow_node(workspace_id,issue_id) WHERE issue_id IS NOT NULL;
