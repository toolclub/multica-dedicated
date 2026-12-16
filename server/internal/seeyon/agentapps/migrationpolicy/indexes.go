// Package migrationpolicy declares migration hooks owned by Agent Applications.
package migrationpolicy

// ConcurrentUpIndexes maps each concurrent build to its invalid-index cleanup.
// Retrying an interrupted IF NOT EXISTS build must not accept an invalid index.
func ConcurrentUpIndexes() map[string]string {
	return map[string]string{
		"seeyon_036_agent_app_binding_unique": "seeyon_agent_app_binding_unique",
	}
}
