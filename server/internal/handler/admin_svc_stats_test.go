package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestSvcStats_Gate covers the auth boundary shared by both /api/svc/*
// handlers. Unlike /api/admin/* there is no user identity at all: the only
// accepted credential is the shared service token, compared in constant
// time. The handlers run against a zero Handler (nil DB) because a passing
// gate on this route must never touch the database — that is the point of
// not reusing the super-admin/PAT path.
func TestSvcStats_Gate(t *testing.T) {
	const token = "svc-test-token-0123456789"
	t.Setenv("MULTICA_STATS_TOKEN", token)
	h := &Handler{}

	routes := []struct {
		name    string
		path    string
		handler http.HandlerFunc
	}{
		{"usage", "/api/svc/usage", h.GetSvcUsage},
		{"stats", "/api/svc/stats", h.GetSvcStats},
	}

	cases := []struct {
		name   string
		header func(req *http.Request)
		want   int
	}{
		{name: "no token is rejected", header: func(req *http.Request) {}, want: http.StatusUnauthorized},
		{
			name: "wrong token is rejected",
			header: func(req *http.Request) {
				req.Header.Set("Authorization", "Bearer not-the-token")
			},
			want: http.StatusUnauthorized,
		},
		{
			name: "non-bearer scheme is rejected",
			header: func(req *http.Request) {
				req.Header.Set("Authorization", "Basic "+token)
			},
			want: http.StatusUnauthorized,
		},
		{
			name: "bare token without scheme is rejected",
			header: func(req *http.Request) {
				req.Header.Set("Authorization", token)
			},
			want: http.StatusUnauthorized,
		},
		{
			name: "empty bearer value is rejected",
			header: func(req *http.Request) {
				req.Header.Set("Authorization", "Bearer ")
			},
			want: http.StatusUnauthorized,
		},
	}

	for _, route := range routes {
		for _, tc := range cases {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				req := testutil.JSONRequest(http.MethodGet, route.path, nil)
				tc.header(req)
				resp := testutil.Call(t, route.handler, req).Want(tc.want)
				if tc.want == http.StatusUnauthorized && resp.Header().Get("WWW-Authenticate") == "" {
					t.Errorf("%s: 401 response must carry WWW-Authenticate", route.name)
				}
			})
		}
	}
}

// TestSvcStats_NoTokenConfigured fails closed: with MULTICA_STATS_TOKEN unset
// the routes must refuse every caller (503, so an operator pointing a
// dashboard at an unconfigured instance gets a distinct signal) rather than
// serve aggregates anonymously.
func TestSvcStats_NoTokenConfigured(t *testing.T) {
	t.Setenv("MULTICA_STATS_TOKEN", "")
	h := &Handler{}

	for name, handler := range map[string]http.HandlerFunc{
		"usage": h.GetSvcUsage,
		"stats": h.GetSvcStats,
	} {
		req := testutil.JSONRequest(http.MethodGet, "/api/svc/"+name, nil)
		req.Header.Set("Authorization", "Bearer anything")
		testutil.Call(t, handler, req).Want(http.StatusServiceUnavailable)
	}
}

// TestSvcStats_TokenConfiguredAccepts trims and serves a 200 to a caller
// holding the exact bearer token, proving the gate passes before any DB
// access is attempted (nil DB would panic on compute).
func TestSvcStats_TokenConfiguredAccepts(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_STATS_TOKEN", "svc-accept-token")
	h := testHandler

	for name, handler := range map[string]http.HandlerFunc{
		"usage": h.GetSvcUsage,
		"stats": h.GetSvcStats,
	} {
		req := testutil.JSONRequest(http.MethodGet, "/api/svc/"+name, nil)
		req.Header.Set("Authorization", "Bearer svc-accept-token")
		testutil.Call(t, handler, req).Want(http.StatusOK)
	}
}

// TestSvcUsage_TrimmedToAggregates pins the payload contract: a dashboard
// token sees tasks / execution counts / tokens / cost / p50-p95 / fail_rate /
// TopN aggregates and NEVER the identity or content fields the admin payload
// carries (workspace/agent/runtime/project ids+names, failure reasons,
// growth series, active/retention blocks). The test drives trimSvcUsage with
// a fully populated admin payload so every dropped field is represented.
func TestSvcUsage_TrimmedToAggregates(t *testing.T) {
	in := AdminUsageResponse{
		RangeDays:   30,
		GeneratedAt: "2026-11-03T00:00:00Z",
		Kpis: AdminUsageKpis{
			Tasks: 100, Failures: 10, FailRate: 0.1, RuntimeSeconds: 3600,
			CostUsdTicks: 1234, InputTokens: 10, OutputTokens: 20,
			CacheReadTokens: 30, CacheWriteTokens: 40, TotalTokens: 100,
			ActiveWorkspaces: 5, ActiveUsers: 7, TotalWorkspaces: 9, TotalUsers: 11,
			TotalIssues: 13, TotalAgents: 15, TotalRuntimes: 17, OnlineRuntimes: 3,
		},
		Trend: []AdminUsageTrendPoint{{
			Date: "2026-11-01", Tasks: 4, Failures: 1, RuntimeSeconds: 60,
			CostUsdTicks: 5, InputTokens: 1, OutputTokens: 2,
			CacheReadTokens: 3, CacheWriteTokens: 4,
		}},
		Growth: []AdminUsageGrowthPoint{{
			Date: "2026-11-01", Signups: 1, Workspaces: 1, Issues: 1, Agents: 1, ChatMessages: 1,
		}},
		FailureReasons: []AdminUsageFailureRow{{Reason: "model_overloaded", Count: 3}},
		ByWorkspace: []AdminUsageWorkspaceRow{{
			WorkspaceID: "ws-uuid", Name: "Acme Workspace", Slug: "acme",
			Tasks: 8, RuntimeSeconds: 100, P50Seconds: 10, P95Seconds: 20,
			AvgWaitSeconds: 1, CostUsdTicks: 7, TotalTokens: 50,
		}},
		ByAgent: []AdminUsageAgentRow{{
			AgentID: "agent-uuid", Name: "Helper", WorkspaceName: "Acme Workspace",
			Tasks: 6, RuntimeSeconds: 80, P50Seconds: 8, P95Seconds: 16,
			AvgWaitSeconds: 2, CostUsdTicks: 5, TotalTokens: 40,
		}},
		ByRuntime: []AdminUsageRuntimeRow{{
			RuntimeID: "runtime-uuid", Name: "MacBook", Provider: "local", WorkspaceName: "Acme Workspace",
			Tasks: 4, RuntimeSeconds: 60, P50Seconds: 6, P95Seconds: 12,
			AvgWaitSeconds: 3, CostUsdTicks: 3, TotalTokens: 30,
		}},
		ByProject: []AdminUsageProjectRow{{
			ProjectID: "project-uuid", Name: "Migration", WorkspaceName: "Acme Workspace",
			Tasks: 2, RuntimeSeconds: 40, P50Seconds: 4, P95Seconds: 8,
			AvgWaitSeconds: 4, CostUsdTicks: 1, TotalTokens: 20,
		}},
		ByModel: []AdminUsageModelRow{{
			Provider: "anthropic", Model: "claude-sonnet-4-5", CostUsdTicks: 9, TotalTokens: 90,
		}},
		Clients: AdminUsageClients{
			Daily:    []AdminUsageClientPoint{{Date: "2026-11-01", Web: 3, Desktop: 2}},
			OS:       []AdminUsageBreakdownRow{{Key: "macOS", Count: 4}},
			Versions: []AdminUsageBreakdownRow{{Key: "0.6.0", Count: 4}},
		},
		RuntimeFleet: []AdminUsageRuntimeProviderRow{{Provider: "local", Total: 6, Online: 2}},
		Active:       AdminUsageActive{DAU: 3, WAU: 5, MAU: 7, PrevWeekUsers: 4, ReturningUsers: 2, Retention7d: 0.5},
		Budget:       AdminUsageBudget{Configured: true, MonthlyUsdTicks: 1000, MonthToDateTicks: 100, OverageTicks: 0, UsedFraction: 0.1},
	}

	out := trimSvcUsage(in)
	body, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal trimmed payload: %v", err)
	}
	s := string(body)

	for _, want := range []string{
		`"tasks":100`, `"fail_rate":0.1`, `"cost_usd_ticks":1234`, `"total_tokens":100`,
		`"p50_seconds":10`, `"p95_seconds":20`, `"by_model"`, `"runtime_fleet"`, `"rank":1`,
		`"active_users":7`, // window-level aggregate count, not an identity
	} {
		if !strings.Contains(s, want) {
			t.Errorf("trimmed usage payload missing aggregate %q", want)
		}
	}

	for _, forbidden := range []string{
		"ws-uuid", "Acme Workspace", "acme", // workspace identity
		"agent-uuid", "Helper", // agent identity
		"runtime-uuid", "MacBook", // runtime identity
		"project-uuid", "Migration", // project identity
		"model_overloaded",  // failure reasons (task content)
		"growth", "signups", // user growth series
		"dau", "wau", "mau", "retention_7d", // user-level activity
		"\"os\"", "versions", "desktop", "macOS", // client breakdowns
		"budget", "used_fraction", // operator budget
		"total_users", "active_workspaces", // user/workspace population counters
	} {
		if strings.Contains(s, forbidden) {
			t.Errorf("trimmed usage payload leaks %q", forbidden)
		}
	}
}

// TestSvcStats_TrimmedToAggregates pins the stats-side contract: backlog
// shape, throughput, and CLI version adoption survive; top-creator identities
// and project names do not.
func TestSvcStats_TrimmedToAggregates(t *testing.T) {
	in := AdminStatsResponse{
		RangeDays:   30,
		GeneratedAt: "2026-11-03T00:00:00Z",
		IssueStatus: []AdminStatsCountRow{{Key: "todo", Count: 12}},
		IssuePriority: []AdminStatsCountRow{
			{Key: "high", Count: 4},
		},
		Throughput: []AdminStatsDayPoint{{Date: "2026-11-01", Issues: 5, Comments: 9}},
		TopCreators: []AdminStatsCreatorRow{{
			UserID: "user-uuid", Name: "Alice", Email: "alice@example.com", Issues: 10, Comments: 20,
		}},
		Projects: []AdminStatsProjectRow{{
			ProjectID: "project-uuid", Title: "Migration", WorkspaceName: "Acme Workspace",
			Issues: 7, Done: 3, Open: 4,
		}},
		CLIVersions: []AdminStatsCLIRow{{Version: "0.6.0", Count: 6}},
	}

	out := trimSvcStats(in)
	body, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal trimmed payload: %v", err)
	}
	s := string(body)

	for _, want := range []string{
		`"issue_status"`, `"todo"`, `"throughput"`, `"issues_created":5`, `"cli_versions"`, `"0.6.0"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("trimmed stats payload missing aggregate %q", want)
		}
	}
	for _, forbidden := range []string{
		"user-uuid", "Alice", "alice@example.com", "top_creators",
		"project-uuid", "Migration", "Acme Workspace", "projects",
	} {
		if strings.Contains(s, forbidden) {
			t.Errorf("trimmed stats payload leaks %q", forbidden)
		}
	}
}

// TestSvcUsage_AdminEndpointsUnaffected pins the boundary in the other
// direction: the svc handlers must not change what /api/admin/* accepts. A
// super admin keeps 200; the service token alone (no user identity) must not
// unlock the admin route.
func TestSvcUsage_AdminEndpointsUnaffected(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_STATS_TOKEN", "svc-token")
	h := testHandler

	adminID := dbfx.Insert(t, "user", testutil.Cols{
		"name":           "Svc Boundary Admin",
		"email":          "svc-boundary-admin@multica.ai",
		"is_super_admin": true,
	})

	// Super admin keeps full access.
	for name, handler := range map[string]http.HandlerFunc{
		"usage": h.GetAdminUsage,
		"stats": h.GetAdminStats,
	} {
		req := newRequestAs(adminID, http.MethodGet, "/api/admin/"+name, nil)
		testutil.Call(t, handler, req).Want(http.StatusOK)
	}

	// The service token alone is not a user credential: no X-User-ID means
	// requireSuperAdmin rejects with 401 before anything else runs.
	for name, handler := range map[string]http.HandlerFunc{
		"usage": h.GetAdminUsage,
		"stats": h.GetAdminStats,
	} {
		req := testutil.JSONRequest(http.MethodGet, "/api/admin/"+name, nil)
		req.Header.Set("Authorization", "Bearer svc-token")
		testutil.Call(t, handler, req).Want(http.StatusUnauthorized)
	}
}
