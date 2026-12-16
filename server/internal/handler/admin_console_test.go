package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestAdminConsole_Gate covers the security boundary shared by every
// /api/admin/* handler: no identity → 401, identity but not a super admin →
// 403.
//
// The handlers run against a zero Handler whose Queries is nil, which is the
// "lookup cannot confirm admin" case — middleware.IsSuperAdmin returns false
// when queries are nil — so the test needs no database and does not depend on
// testHandler being wired.
func TestAdminConsole_Gate(t *testing.T) {
	h := &Handler{}

	routes := []struct {
		name    string
		method  string
		path    string
		handler http.HandlerFunc
	}{
		{"workspaces", http.MethodGet, "/api/admin/workspaces", h.ListAdminWorkspaces},
		{"agents", http.MethodGet, "/api/admin/agents", h.ListAdminAgents},
		{"users", http.MethodGet, "/api/admin/users", h.ListAdminUsers},
		{"runtimes", http.MethodGet, "/api/admin/runtimes", h.ListAdminRuntimes},
		{"health", http.MethodGet, "/api/admin/health", h.GetAdminHealth},
		{"usage", http.MethodGet, "/api/admin/usage", h.GetAdminUsage},
		{"stats", http.MethodGet, "/api/admin/stats", h.GetAdminStats},
		{"get config", http.MethodGet, "/api/admin/config", h.GetAdminInstanceConfig},
		{"update config", http.MethodPut, "/api/admin/config", h.UpdateAdminInstanceConfig},
		{
			"set super admin",
			http.MethodPatch,
			"/api/admin/users/00000000-0000-0000-0000-000000000001/super-admin",
			h.SetAdminUserSuperAdmin,
		},
	}

	cases := []struct {
		name   string
		userID string
		want   int
	}{
		{name: "anonymous is rejected", want: http.StatusUnauthorized},
		{
			name:   "non admin is rejected",
			userID: "00000000-0000-0000-0000-000000000000",
			want:   http.StatusForbidden,
		},
	}

	for _, route := range routes {
		for _, tc := range cases {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				req := httptest.NewRequest(route.method, route.path, nil)
				if tc.userID != "" {
					req.Header.Set("X-User-ID", tc.userID)
				}
				testutil.Call(t, route.handler, req).Want(tc.want)
			})
		}
	}
}

// TestAdminConsole_ListWorkspaces_CarriesCLIVersionAndOwner pins the Seeyon
// console extension on GET /api/admin/workspaces: each row must surface the
// freshest runtime CLI version and the current owner, so an operator can audit
// a workspace without opening it.
func TestAdminConsole_ListWorkspaces_CarriesCLIVersionAndOwner(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	adminID := dbfx.Insert(t, "user", testutil.Cols{
		"name":           "Console Admin",
		"email":          "console-admin@multica.ai",
		"is_super_admin": true,
	})
	ownerID := dbfx.Insert(t, "user", testutil.Cols{
		"name":  "Console Owner",
		"email": "console-owner@multica.ai",
	})

	wsID := dbfx.Insert(t, "workspace", testutil.Cols{
		"name":         "Console CLI Workspace",
		"slug":         "console-cli-workspace",
		"issue_prefix": "CCW",
	})

	dbfx.Insert(t, "member", testutil.Cols{
		"workspace_id": wsID,
		"user_id":      ownerID,
		"role":         "owner",
		"created_at":   testutil.Raw("now() - interval '1 hour'"),
	})

	dbfx.Insert(t, "agent_runtime", testutil.Cols{
		"workspace_id": wsID,
		"name":         "Console CLI Runtime",
		"runtime_mode": "local",
		"provider":     "console_test",
		"status":       "online",
		"metadata":     testutil.Raw(`'{"cli_version": "0.4.44-ldap.20260923.11"}'::jsonb`),
		"last_seen_at": testutil.Raw("now()"),
	})

	req := newRequestAs(adminID, http.MethodGet, "/api/admin/workspaces", nil)
	var rows []map[string]any
	testutil.Call(t, testHandler.ListAdminWorkspaces, req).Want(http.StatusOK).JSON(&rows)

	var got map[string]any
	for _, row := range rows {
		if row["id"] == wsID {
			got = row
			break
		}
	}
	if got == nil {
		t.Fatalf("workspace %s missing from /api/admin/workspaces", wsID)
	}

	if got["cli_version"] != "0.4.44-ldap.20260923.11" {
		t.Errorf("cli_version = %v, want the runtime's reported version", got["cli_version"])
	}
	if got["owner_name"] != "Console Owner" {
		t.Errorf("owner_name = %v, want Console Owner", got["owner_name"])
	}
	if got["owner_email"] != "console-owner@multica.ai" {
		t.Errorf("owner_email = %v, want console-owner@multica.ai", got["owner_email"])
	}
	if got["window_days"] != float64(7) {
		t.Errorf("window_days = %v, want the default 7", got["window_days"])
	}
}

// TestAdminConsole_ListAgents_ReportsActivityAndWorkspace covers the agent
// list added for the console: cross-workspace discovery, runtime
// reachability, current workload, recent task activity, and the matching
// activity rollups on the workspace row.
func TestAdminConsole_ListAgents_ReportsActivityAndWorkspace(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	adminID := dbfx.Insert(t, "user", testutil.Cols{
		"name":           "Agent Console Admin",
		"email":          "console-agent-admin@multica.ai",
		"is_super_admin": true,
	})

	wsID := dbfx.Insert(t, "workspace", testutil.Cols{
		"name":         "Admin Activity WS",
		"slug":         "admin-activity-ws",
		"issue_prefix": "AAW",
	})
	runtimeID := dbfx.Runtime(t, "Admin Activity Runtime", testutil.Cols{"workspace_id": wsID})
	agentID := dbfx.Agent(t, "Admin Activity Agent", runtimeID, testutil.Cols{
		"workspace_id": wsID,
		"owner_id":     adminID,
	})
	issueID := dbfx.Issue(t, "Admin activity issue", testutil.Cols{"workspace_id": wsID})

	// One task finished inside the 7-day window, one still running, and one
	// terminal task older than the 30-day scan bound — the last must not leak
	// into either count.
	dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":     issueID,
		"status":       "completed",
		"completed_at": testutil.Raw("now() - interval '1 day'"),
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":   issueID,
		"status":     "running",
		"runtime_id": runtimeID,
		"started_at": testutil.Raw("now() - interval '5 minutes'"),
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":     issueID,
		"status":       "completed",
		"completed_at": testutil.Raw("now() - interval '40 days'"),
	})

	req := newRequestAs(adminID, http.MethodGet, "/api/admin/agents", nil)
	var agents []map[string]any
	testutil.Call(t, testHandler.ListAdminAgents, req).Want(http.StatusOK).JSON(&agents)

	var got map[string]any
	for _, row := range agents {
		if row["id"] == agentID {
			got = row
			break
		}
	}
	if got == nil {
		t.Fatalf("agent %s missing from /api/admin/agents", agentID)
	}
	if got["workspace_id"] != wsID {
		t.Errorf("workspace_id = %v, want %s", got["workspace_id"], wsID)
	}
	if got["workspace_name"] != "Admin Activity WS" {
		t.Errorf("workspace_name = %v, want Admin Activity WS", got["workspace_name"])
	}
	if got["runtime_status"] != "online" {
		t.Errorf("runtime_status = %v, want online", got["runtime_status"])
	}
	if got["owner_name"] != "Agent Console Admin" {
		t.Errorf("owner_name = %v, want the agent's owner", got["owner_name"])
	}
	if got["owner_email"] != "console-agent-admin@multica.ai" {
		t.Errorf("owner_email = %v, want the agent owner's email", got["owner_email"])
	}
	if got["running_count"] != float64(1) {
		t.Errorf("running_count = %v, want 1", got["running_count"])
	}
	if got["queued_count"] != float64(0) {
		t.Errorf("queued_count = %v, want 0", got["queued_count"])
	}
	if got["tasks"] != float64(1) {
		t.Errorf("tasks = %v, want 1", got["tasks"])
	}
	if got["last_active_at"] == nil {
		t.Error("last_active_at = nil, want the recent completed task's timestamp")
	}

	wsReq := newRequestAs(adminID, http.MethodGet, "/api/admin/workspaces", nil)
	var workspaces []map[string]any
	testutil.Call(t, testHandler.ListAdminWorkspaces, wsReq).Want(http.StatusOK).JSON(&workspaces)

	var ws map[string]any
	for _, row := range workspaces {
		if row["id"] == wsID {
			ws = row
			break
		}
	}
	if ws == nil {
		t.Fatalf("workspace %s missing from /api/admin/workspaces", wsID)
	}
	if ws["runtime_online_count"] != float64(1) {
		t.Errorf("runtime_online_count = %v, want 1", ws["runtime_online_count"])
	}
	if ws["tasks"] != float64(1) {
		t.Errorf("workspace tasks = %v, want 1", ws["tasks"])
	}
	if ws["last_active_at"] == nil {
		t.Error("workspace last_active_at = nil, want the recent completed task's timestamp")
	}
}

// TestAdminConsole_GetStats_ReportsBacklogThroughputAndContributors pins the
// reporting aggregates behind the /admin/stats page: current backlog shape,
// daily throughput, and top contributors over the window.
func TestAdminConsole_GetStats_ReportsBacklogThroughputAndContributors(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	adminID := dbfx.Insert(t, "user", testutil.Cols{
		"name":           "Stats Console Admin",
		"email":          "console-stats-admin@multica.ai",
		"is_super_admin": true,
	})

	issueID := dbfx.Issue(t, "Stats throughput issue", testutil.Cols{
		"status":   "todo",
		"priority": "high",
	})
	dbfx.Comment(t, issueID, "stats comment")

	req := newRequestAs(adminID, http.MethodGet, "/api/admin/stats?days=30", nil)
	var payload map[string]any
	testutil.Call(t, testHandler.GetAdminStats, req).Want(http.StatusOK).JSON(&payload)

	statuses, ok := payload["issue_status"].([]any)
	if !ok || len(statuses) == 0 {
		t.Fatalf("issue_status missing or empty: %#v", payload["issue_status"])
	}
	foundTodo := false
	for _, raw := range statuses {
		row := raw.(map[string]any)
		if row["key"] == "todo" && row["count"].(float64) >= 1 {
			foundTodo = true
		}
	}
	if !foundTodo {
		t.Errorf("issue_status = %#v, want a todo bucket", statuses)
	}

	if priorities, ok := payload["issue_priority"].([]any); !ok || len(priorities) == 0 {
		t.Fatalf("issue_priority missing or empty")
	}

	throughput, ok := payload["throughput"].([]any)
	if !ok || len(throughput) == 0 {
		t.Fatalf("throughput missing or empty")
	}
	sawIssue := false
	sawComment := false
	for _, raw := range throughput {
		row := raw.(map[string]any)
		if row["issues_created"].(float64) >= 1 {
			sawIssue = true
		}
		if row["comments"].(float64) >= 1 {
			sawComment = true
		}
	}
	if !sawIssue || !sawComment {
		t.Errorf("throughput = %#v, want the created issue and comment counted", throughput)
	}

	creators, ok := payload["top_creators"].([]any)
	if !ok || len(creators) == 0 {
		t.Fatalf("top_creators missing or empty")
	}
	if creators[0].(map[string]any)["issues"].(float64) < 1 {
		t.Errorf("top_creators[0] = %#v, want the fixture creator", creators[0])
	}
}
