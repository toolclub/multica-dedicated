package handler

import (
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/executionlease"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestExecutionStopPendingResponse(t *testing.T) {
	for _, tc := range []struct {
		name, status, reason string
		ack, pending         bool
	}{
		{"unacknowledged lease stop", "cancelled", executionlease.FailureLeaseLapsed, false, true},
		{"acknowledged stop", "cancelled", executionlease.FailureLeaseLapsed, true, false},
		{"ordinary user cancellation", "cancelled", "user_cancelled", false, false},
		{"normal running task", "running", "", false, false},
		{"failed run", "failed", executionlease.FailureLeaseLapsed, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := db.AgentTaskQueue{Status: tc.status, FailureReason: pgtype.Text{String: tc.reason, Valid: tc.reason != ""}, LdapStopAckAt: pgtype.Timestamptz{Valid: tc.ack}}
			data, err := json.Marshal(taskToResponse(task, ""))
			if err != nil {
				t.Fatal(err)
			}
			var out map[string]any
			if err := json.Unmarshal(data, &out); err != nil {
				t.Fatal(err)
			}
			if got := out["execution_stop_pending"] == true; got != tc.pending {
				t.Fatalf("stop pending=%v want %v: %s", got, tc.pending, data)
			}
		})
	}
}
