package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestAgentVariableReadinessReportsMissingAndConflicts(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	agentID := dbfx.Agent(t, "readiness-conflict", handlerTestRuntimeID(t), testutil.Cols{
		"instructions": "use $READY_TOKEN",
		"custom_env":   testutil.Raw(`'{"READY_TOKEN":"agent-value"}'::jsonb`),
	})

	call := func() AgentVariableReadinessResponse {
		t.Helper()
		req := newRequest(http.MethodGet, "/api/agents/"+agentID+"/variable-readiness", nil)
		req = withURLParam(req, "id", agentID)
		req = withWorkspaceMemberContext(t, req, testWorkspaceID)
		rec := testutil.Call(t, testHandler.GetAgentVariableReadiness, req).Want(http.StatusOK)
		var out AgentVariableReadinessResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode readiness: %v", err)
		}
		return out
	}

	// No value yet: both missing and conflicting.
	out := call()
	if out.OK {
		t.Fatalf("expected not ready without the user variable, got %+v", out)
	}
	if len(out.Missing) != 1 || out.Missing[0] != "READY_TOKEN" {
		t.Fatalf("missing = %v, want [READY_TOKEN]", out.Missing)
	}
	if len(out.Conflicts) != 1 || out.Conflicts[0] != "READY_TOKEN" {
		t.Fatalf("conflicts = %v, want [READY_TOKEN]", out.Conflicts)
	}

	// Configured but still clashing with the agent's own environment.
	setConfirmationVariable(t, "READY_TOKEN", "user-value")
	out = call()
	if out.OK {
		t.Fatalf("expected conflict to keep the agent not ready, got %+v", out)
	}
	if len(out.Missing) != 0 {
		t.Fatalf("missing = %v, want none after configuring", out.Missing)
	}
	if len(out.Conflicts) != 1 {
		t.Fatalf("conflicts = %v, want [READY_TOKEN]", out.Conflicts)
	}
}

func TestUpdateIssueVariableConflictLeavesSystemNotice(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	agentID := dbfx.Agent(t, "assign-conflict", handlerTestRuntimeID(t), testutil.Cols{
		"instructions": "use $CONFLICT_NOTICE",
		"custom_env":   testutil.Raw(`'{"CONFLICT_NOTICE":"agent-value"}'::jsonb`),
	})
	setConfirmationVariable(t, "CONFLICT_NOTICE", "user-value")
	issueID := dbfx.Issue(t, "assign conflict notice", testutil.Cols{"workspace_id": testWorkspaceID})

	req := newRequest(http.MethodPatch, "/api/issues/"+issueID, map[string]any{
		"assignee_type": "agent",
		"assignee_id":   agentID,
	})
	req = withURLParam(req, "id", issueID)
	req = withWorkspaceMemberContext(t, req, testWorkspaceID)
	req.Header.Set("Accept-Language", "zh-CN")
	testutil.Call(t, testHandler.UpdateIssue, req).Want(http.StatusOK)

	var content string
	if err := testPool.QueryRow(context.Background(), `
		SELECT content FROM comment
		WHERE issue_id = $1 AND author_type = 'system'
		ORDER BY created_at DESC LIMIT 1
	`, issueID).Scan(&content); err != nil {
		t.Fatalf("load system notice: %v", err)
	}
	if !strings.Contains(content, "CONFLICT_NOTICE") || !strings.Contains(content, "环境变量同名") {
		t.Fatalf("system notice = %q, want the conflicting name and a Chinese reason", content)
	}
	if n := countIssueTasks(t, issueID); n != 0 {
		t.Fatalf("conflict assign enqueued %d tasks, want none", n)
	}
}

func TestSquadVariableReadinessUsesLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	leader := dbfx.Agent(t, "squad-readiness-leader", handlerTestRuntimeID(t), testutil.Cols{
		"instructions": "use $SQUAD_TOKEN",
		"custom_env":   testutil.Raw(`'{"SQUAD_TOKEN":"agent-value"}'::jsonb`),
	})
	squadID := dbfx.Squad(t, "squad-readiness", leader)
	setConfirmationVariable(t, "SQUAD_TOKEN", "user-value")

	req := newRequest(http.MethodGet, "/api/squads/"+squadID+"/variable-readiness", nil)
	req = withURLParam(req, "id", squadID)
	req = withWorkspaceMemberContext(t, req, testWorkspaceID)
	rec := testutil.Call(t, testHandler.GetSquadVariableReadiness, req).Want(http.StatusOK)
	var out AgentVariableReadinessResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode squad readiness: %v", err)
	}
	if len(out.RequiredVariables) != 1 || out.RequiredVariables[0] != "SQUAD_TOKEN" {
		t.Fatalf("required = %v, want [SQUAD_TOKEN] (leader's references)", out.RequiredVariables)
	}
	if len(out.Conflicts) != 1 || out.Conflicts[0] != "SQUAD_TOKEN" {
		t.Fatalf("conflicts = %v, want [SQUAD_TOKEN]", out.Conflicts)
	}
	if out.OK {
		t.Fatalf("expected squad not ready, got %+v", out)
	}
}

func TestAgentVariableReadinessRequiresCurrentShare(t *testing.T) {
	wireVariables(t)
	receiver, id := seedConfirmationAgent(t, "variable-readiness", "use $READINESS_TOKEN")
	read := func(workspace string, want int) {
		t.Helper()
		req := newRequest(http.MethodGet, "/api/agents/"+id+"/variable-readiness", nil)
		req = withWorkspaceMemberContext(t, withURLParam(req, "id", id), workspace)
		testutil.Call(t, testHandler.GetAgentVariableReadiness, req).Want(want)
	}
	read(receiver, http.StatusOK)
	read(testWorkspaceID, http.StatusNotFound)
	dbfx.Exec(t, "DELETE FROM agent_workspace_share WHERE agent_id=$1 AND workspace_id=$2", id, receiver)
	read(receiver, http.StatusNotFound)
}
