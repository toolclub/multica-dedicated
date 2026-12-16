CREATE INDEX CONCURRENTLY IF NOT EXISTS seeyon_workflow_run_lookup ON seeyon_workflow_run(workspace_id,document_id,node_id,round,created_at DESC);
