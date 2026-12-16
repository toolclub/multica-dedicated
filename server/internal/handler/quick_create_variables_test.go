package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/agent"
)

// Quick-create via an agent that references a variable must tell the invoker
// which variable to configure instead of a generic 500 — the mention path
// already returns the structured reason (spec C-10/C-11).
func TestQuickCreateIssueReportsMissingVariables(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	ctx := context.Background()

	agentID := dbfx.Agent(t, "quick-create-missing-var-agent", handlerTestRuntimeID(t), testutil.Cols{
		"instructions": "Provision a server using $QC_MISSING_VAR.",
	})

	var runtimeID string
	if err := testPool.QueryRow(ctx,
		`SELECT runtime_id FROM agent WHERE id = $1`, agentID).Scan(&runtimeID); err != nil {
		t.Fatalf("fetch agent runtime: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`UPDATE agent_runtime SET metadata = jsonb_build_object('cli_version', $1::text) WHERE id = $2`,
		agent.MinQuickCreateFieldsCLIVersion, runtimeID); err != nil {
		t.Fatalf("bump runtime cli_version: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`UPDATE agent_runtime SET metadata = '{}'::jsonb WHERE id = $1`, runtimeID)
	})

	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/issues/quick-create", map[string]any{
		"agent_id": agentID,
		"prompt":   "帮我申请一台 linux 服务器",
	})
	testHandler.QuickCreateIssue(w, req)

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v (%s)", err, w.Body.String())
	}
	if body["code"] != "agent_unavailable" {
		t.Fatalf("code = %v, want agent_unavailable", body["code"])
	}
	if body["reason_code"] != "missing_variables" {
		t.Fatalf("reason_code = %v, want missing_variables", body["reason_code"])
	}
	reason, _ := body["reason"].(string)
	if !strings.Contains(reason, "QC_MISSING_VAR") {
		t.Fatalf("reason must name the missing variable, got %q", reason)
	}
	// The names ride on `detail` so the client can render its own language
	// instead of echoing the English reason.
	detail, _ := body["detail"].([]any)
	found := false
	for _, d := range detail {
		if d == "QC_MISSING_VAR" {
			found = true
		}
	}
	if !found {
		t.Fatalf("detail must list QC_MISSING_VAR, got %v", body["detail"])
	}
}
