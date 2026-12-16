package executionlease

import db "github.com/multica-ai/multica/server/pkg/db/generated"

// StopPending is display metadata, not authority to retry a dispatch.
func StopPending(task db.AgentTaskQueue) bool {
	return task.Status == "cancelled" && task.FailureReason.Valid && task.FailureReason.String == FailureLeaseLapsed && !task.LdapStopAckAt.Valid
}
