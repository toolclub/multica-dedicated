// Package migrationpolicy declares migration hooks owned by execution leases.
package migrationpolicy

// ConcurrentUpIndexes registers lease indexes for invalid-index cleanup on retry.
func ConcurrentUpIndexes() map[string]string {
	return map[string]string{
		"seeyon_045_execution_lease_expiry":  "seeyon_execution_lease_expiry",
		"seeyon_046_execution_lease_pending": "seeyon_execution_lease_pending",
		"seeyon_047_execution_lease_task":    "seeyon_execution_lease_task",
	}
}
