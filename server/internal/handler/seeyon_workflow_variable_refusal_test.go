package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// A workflow handoff (MUL-7420) is a fresh assignment that starts a run, so it
// must honour the same fail-closed variable contract as a manual assignment:
// the issue still moves and is handed to the step's handler, but no run is
// queued and the refusal leaves a localized notice on the issue. Without this,
// a handoff would silently start a run with the initiator's overlay missing.
func TestWorkflowHandoffVariableRefusalLeavesNotice(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	seedTestCatalog(t)
	resetDefaultWorkflow(t)

	agentID := dbfx.Agent(t, "handoff-missing-var", handlerTestRuntimeID(t), testutil.Cols{
		"instructions": "use $HANDOFF_MISSING",
	})
	projectID := deliveryProject(t, "Handoff variable refusal", agentID)
	issueID := dbfx.Issue(t, "handoff refusal issue", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"project_id":   projectID,
		"status":       "backlog",
	})

	req := newRequest(http.MethodPatch, "/api/issues/"+issueID, map[string]any{"status": "in_progress"})
	req = withURLParam(req, "id", issueID)
	req = withWorkspaceMemberContext(t, req, testWorkspaceID)
	req.Header.Set("Accept-Language", "zh-CN")
	testutil.Call(t, testHandler.UpdateIssue, req).Want(http.StatusOK)

	status, assigneeType, assigneeID := issueStatusAndAssignee(t, issueID)
	if status != "in_progress" || assigneeType != "agent" || assigneeID != agentID {
		t.Fatalf("handoff did not move the issue to the step handler: status=%q type=%q id=%q",
			status, assigneeType, assigneeID)
	}
	if n := countIssueTasks(t, issueID); n != 0 {
		t.Fatalf("variable refusal enqueued %d tasks, want none", n)
	}

	var content string
	if err := testPool.QueryRow(context.Background(), `
		SELECT content FROM comment
		WHERE issue_id = $1 AND author_type = 'system'
		ORDER BY created_at DESC LIMIT 1
	`, issueID).Scan(&content); err != nil {
		t.Fatalf("load system notice: %v", err)
	}
	if !strings.Contains(content, "HANDOFF_MISSING") || !strings.Contains(content, "个人变量") {
		t.Fatalf("system notice = %q, want the missing variable and a Chinese reason", content)
	}
}
