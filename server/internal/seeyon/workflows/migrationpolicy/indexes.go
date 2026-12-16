// Package migrationpolicy declares migration hooks owned by Seeyon workflows.
package migrationpolicy

// ConcurrentUpIndexes maps each concurrent build to its invalid-index cleanup.
// Retrying an interrupted IF NOT EXISTS build must not accept an invalid index.
func ConcurrentUpIndexes() map[string]string {
	return map[string]string{
		"seeyon_028_workflow_execution_unique":   "seeyon_workflow_execution_unique",
		"seeyon_029_workflow_node_unique":        "seeyon_workflow_node_unique",
		"seeyon_030_workflow_operation_unique":   "seeyon_workflow_operation_unique",
		"seeyon_031_workflow_node_issue":         "seeyon_workflow_node_issue",
		"seeyon_032_workflow_run_unique":         "seeyon_workflow_run_unique",
		"seeyon_038_workflow_run_lookup":         "seeyon_workflow_run_lookup",
		"seeyon_039_workflow_operation_state":    "seeyon_workflow_operation_state",
		"seeyon_041_workflow_receipt_compaction": "seeyon_workflow_receipt_compaction",
		"seeyon_042_workflow_execution_cursor":   "seeyon_workflow_execution_cursor",
	}
}
