package handler

// Read-only service-token views over the admin usage / stats aggregates
// (Seeyon customization).
//
// MOTIVATION: the only existing way to read these numbers is /api/admin/*,
// which requires an instance super admin. A PAT carries no scope, so handing
// one to a dashboard or scrape job means handing out full super-admin power.
// These endpoints give external read-only consumers (big-screen dashboards,
// ops scrapers) exactly the platform-level aggregates and nothing else.
//
// DESIGN CONSTRAINT: a thin wrapper layer only. The payloads are derived by
// the existing computeAdminUsage / computeAdminStats (same SQL, same caches,
// same day-bucket semantics) and then trimmed to aggregates before they leave
// the process; no SQL is duplicated or changed. Every identity-bearing or
// content-bearing field the admin payloads carry is dropped here:
//
//   usage: user growth series, workspace/agent/runtime/project ids+names,
//          client OS/version breakdowns, failure reasons, DAU/WAU/MAU and
//          retention blocks (window-level active_users KPI aggregate stays:
//          it is a count, not an identity)
//   stats: top-creator user ids/names/emails, project ids/titles/names
//
// AUTH: a single shared service token from the MULTICA_STATS_TOKEN
// environment variable, compared in constant time. The token is deliberately
// NOT a PAT and never touches the PAT/JWT/daemon verification paths: there is
// no database lookup, no user resolution, and no way to widen this credential
// into anything but these two GET endpoints. Unconfigured (empty token) =>
// both routes answer 503 so a forgotten env var is a loud misconfiguration,
// never an open endpoint.
//
// Day buckets are UTC, inherited from admin_usage.go.

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strings"
	"time"
)

const svcStatsTokenEnv = "MULTICA_STATS_TOKEN"

// svcStatsToken returns the configured service token, trimmed. Read per
// request: these endpoints are low-QPS dashboards, and reading live means a
// rotation takes effect without a restart.
func svcStatsToken() string {
	return strings.TrimSpace(os.Getenv(svcStatsTokenEnv))
}

// requireSvcToken writes the error response itself and returns false when the
// request does not carry exactly the configured service token as a bearer
// token. Callers return immediately when false.
func (h *Handler) requireSvcToken(w http.ResponseWriter, r *http.Request) bool {
	want := svcStatsToken()
	if want == "" {
		// Fail closed and loud: an operator pointing a dashboard at an
		// unconfigured instance needs a clear signal, not an open route
		// and not a silent 404 they would read as "wrong path".
		writeError(w, http.StatusServiceUnavailable, "stats service token not configured")
		return false
	}

	got, ok := bearerTokenFromRequest(r)
	if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="svc-stats"`)
		writeError(w, http.StatusUnauthorized, "invalid service token")
		return false
	}
	return true
}

// bearerTokenFromRequest extracts a non-empty bearer token from the
// Authorization header (scheme match is case-insensitive, matching the
// /health/realtime precedent in cmd/server). It never inspects cookies or the
// legacy `token` header — those are session/PAT surfaces this route must not
// share.
func bearerTokenFromRequest(r *http.Request) (string, bool) {
	auth := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		return "", false
	}
	got := strings.TrimSpace(auth[len(prefix):])
	if got == "" {
		return "", false
	}
	return got, true
}

// --- service usage payload (aggregates only) ---

// SvcUsageKpis mirrors the aggregate KPI block of AdminUsageKpis.
type SvcUsageKpis struct {
	Tasks            int64   `json:"tasks"`
	Failures         int64   `json:"failures"`
	FailRate         float64 `json:"fail_rate"`
	RuntimeSeconds   int64   `json:"runtime_seconds"`
	CostUsdTicks     int64   `json:"cost_usd_ticks"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	TotalTokens      int64   `json:"total_tokens"`
	ActiveUsers      int64   `json:"active_users"`
}
// AdminUsageTrendPoint (counts and cost only, no growth dimensions).
type SvcUsageTrendPoint struct {
	Date             string `json:"date"`
	Tasks            int64  `json:"tasks"`
	Failures         int64  `json:"failures"`
	RuntimeSeconds   int64  `json:"runtime_seconds"`
	CostUsdTicks     int64  `json:"cost_usd_ticks"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
}

// SvcUsageModelRow is the TopN by-model breakdown; model identity is product
// configuration, not user data, so provider/model stays.
type SvcUsageModelRow struct {
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	CostUsdTicks int64  `json:"cost_usd_ticks"`
	TotalTokens  int64  `json:"total_tokens"`
}

// SvcUsageFleetRow is the runtime fleet provider rollup (counts only).
type SvcUsageFleetRow struct {
	Provider string `json:"provider"`
	Total    int64  `json:"total"`
	Online   int64  `json:"online"`
}

// SvcUsageDimensionRow is the anonymous per-dimension TopN aggregate. IDs and
// names are dropped: only the rank ordering and the aggregate numbers travel.
type SvcUsageDimensionRow struct {
	Rank           int   `json:"rank"`
	Tasks          int64 `json:"tasks"`
	RuntimeSeconds int64 `json:"runtime_seconds"`
	P50Seconds     int64 `json:"p50_seconds"`
	P95Seconds     int64 `json:"p95_seconds"`
	AvgWaitSeconds int64 `json:"avg_wait_seconds"`
	CostUsdTicks   int64 `json:"cost_usd_ticks"`
	TotalTokens    int64 `json:"total_tokens"`
}

// SvcUsageResponse is the trimmed /api/svc/usage payload.
type SvcUsageResponse struct {
	RangeDays    int                    `json:"range_days"`
	GeneratedAt  string                 `json:"generated_at"`
	Kpis         SvcUsageKpis           `json:"kpis"`
	Trend        []SvcUsageTrendPoint   `json:"trend"`
	ByModel      []SvcUsageModelRow     `json:"by_model"`
	RuntimeFleet []SvcUsageFleetRow     `json:"runtime_fleet"`
	ByWorkspace  []SvcUsageDimensionRow `json:"by_workspace"`
	ByAgent      []SvcUsageDimensionRow `json:"by_agent"`
	ByRuntime    []SvcUsageDimensionRow `json:"by_runtime"`
	ByProject    []SvcUsageDimensionRow `json:"by_project"`
}

// adminUsageDimensionRow is the anonymous aggregate tail the four leaderboard
// row types share (everything except their id/name head columns). Declaring
// it once keeps the projection per dimension a two-line loop.
type adminUsageDimensionRow interface {
	taskAggregates() (tasks, runtimeSeconds, p50, p95, avgWait, cost, tokens int64)
}

func trimSvcDimension[T adminUsageDimensionRow](in []T) []SvcUsageDimensionRow {
	out := make([]SvcUsageDimensionRow, 0, len(in))
	for i, row := range in {
		tasks, runtimeSeconds, p50, p95, avgWait, cost, tokens := row.taskAggregates()
		out = append(out, SvcUsageDimensionRow{
			Rank:           i + 1,
			Tasks:          tasks,
			RuntimeSeconds: runtimeSeconds,
			P50Seconds:     p50,
			P95Seconds:     p95,
			AvgWaitSeconds: avgWait,
			CostUsdTicks:   cost,
			TotalTokens:    tokens,
		})
	}
	return out
}

func (r AdminUsageWorkspaceRow) taskAggregates() (int64, int64, int64, int64, int64, int64, int64) {
	return r.Tasks, r.RuntimeSeconds, r.P50Seconds, r.P95Seconds, r.AvgWaitSeconds, r.CostUsdTicks, r.TotalTokens
}

func (r AdminUsageAgentRow) taskAggregates() (int64, int64, int64, int64, int64, int64, int64) {
	return r.Tasks, r.RuntimeSeconds, r.P50Seconds, r.P95Seconds, r.AvgWaitSeconds, r.CostUsdTicks, r.TotalTokens
}

func (r AdminUsageRuntimeRow) taskAggregates() (int64, int64, int64, int64, int64, int64, int64) {
	return r.Tasks, r.RuntimeSeconds, r.P50Seconds, r.P95Seconds, r.AvgWaitSeconds, r.CostUsdTicks, r.TotalTokens
}

func (r AdminUsageProjectRow) taskAggregates() (int64, int64, int64, int64, int64, int64, int64) {
	return r.Tasks, r.RuntimeSeconds, r.P50Seconds, r.P95Seconds, r.AvgWaitSeconds, r.CostUsdTicks, r.TotalTokens
}

// trimSvcUsage projects the admin usage payload onto the aggregate-only
// service view. Pure function, no DB access.
func trimSvcUsage(in AdminUsageResponse) SvcUsageResponse {
	out := SvcUsageResponse{
		RangeDays:   in.RangeDays,
		GeneratedAt: in.GeneratedAt,
		Kpis: SvcUsageKpis{
			Tasks:            in.Kpis.Tasks,
			Failures:         in.Kpis.Failures,
			FailRate:         in.Kpis.FailRate,
			RuntimeSeconds:   in.Kpis.RuntimeSeconds,
			CostUsdTicks:     in.Kpis.CostUsdTicks,
			InputTokens:      in.Kpis.InputTokens,
			OutputTokens:     in.Kpis.OutputTokens,
			CacheReadTokens:  in.Kpis.CacheReadTokens,
			CacheWriteTokens: in.Kpis.CacheWriteTokens,
			TotalTokens:      in.Kpis.TotalTokens,
			ActiveUsers:      in.Kpis.ActiveUsers,
		},
		Trend:        make([]SvcUsageTrendPoint, 0, len(in.Trend)),
		ByModel:      make([]SvcUsageModelRow, 0, len(in.ByModel)),
		RuntimeFleet: make([]SvcUsageFleetRow, 0, len(in.RuntimeFleet)),
		ByWorkspace:  trimSvcDimension(in.ByWorkspace),
		ByAgent:      trimSvcDimension(in.ByAgent),
		ByRuntime:    trimSvcDimension(in.ByRuntime),
		ByProject:    trimSvcDimension(in.ByProject),
	}
	for _, p := range in.Trend {
		out.Trend = append(out.Trend, SvcUsageTrendPoint{
			Date:             p.Date,
			Tasks:            p.Tasks,
			Failures:         p.Failures,
			RuntimeSeconds:   p.RuntimeSeconds,
			CostUsdTicks:     p.CostUsdTicks,
			InputTokens:      p.InputTokens,
			OutputTokens:     p.OutputTokens,
			CacheReadTokens:  p.CacheReadTokens,
			CacheWriteTokens: p.CacheWriteTokens,
		})
	}
	for _, m := range in.ByModel {
		out.ByModel = append(out.ByModel, SvcUsageModelRow{
			Provider:     m.Provider,
			Model:        m.Model,
			CostUsdTicks: m.CostUsdTicks,
			TotalTokens:  m.TotalTokens,
		})
	}
	for _, f := range in.RuntimeFleet {
		out.RuntimeFleet = append(out.RuntimeFleet, SvcUsageFleetRow{
			Provider: f.Provider,
			Total:    f.Total,
			Online:   f.Online,
		})
	}
	return out
}

// GetSvcUsage is the service-token twin of GetAdminUsage. It reuses the admin
// cache and computation unchanged (computeAdminUsage) and trims the payload;
// access is the shared service token, not a super-admin session/PAT.
func (h *Handler) GetSvcUsage(w http.ResponseWriter, r *http.Request) {
	if !h.requireSvcToken(w, r) {
		return
	}
	days := adminUsageParseDays(r.URL.Query().Get("days"))

	adminUsageCache.mu.Lock()
	if entry, hit := adminUsageCache.entries[days]; hit && time.Now().Before(entry.expiresAt) {
		adminUsageCache.mu.Unlock()
		writeJSON(w, http.StatusOK, trimSvcUsage(entry.payload))
		return
	}
	adminUsageCache.mu.Unlock()

	payload, err := h.computeAdminUsage(r.Context(), days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to compute usage")
		return
	}

	adminUsageCache.mu.Lock()
	adminUsageCache.entries[days] = adminUsageCacheEntry{
		payload:   payload,
		expiresAt: time.Now().Add(adminUsageCacheTTL),
	}
	adminUsageCache.mu.Unlock()

	writeJSON(w, http.StatusOK, trimSvcUsage(payload))
}

// --- service stats payload (aggregates only) ---

// SvcStatsResponse is the trimmed /api/svc/stats payload: backlog shape and
// daily throughput only. TopCreators (user ids/names/emails) and Projects
// (ids/titles/workspace names) are user-visible data and are dropped.
type SvcStatsResponse struct {
	RangeDays     int                  `json:"range_days"`
	GeneratedAt   string               `json:"generated_at"`
	IssueStatus   []AdminStatsCountRow `json:"issue_status"`
	IssuePriority []AdminStatsCountRow `json:"issue_priority"`
	Throughput    []AdminStatsDayPoint `json:"throughput"`
	CLIVersions   []AdminStatsCLIRow   `json:"cli_versions"`
}

func trimSvcStats(in AdminStatsResponse) SvcStatsResponse {
	return SvcStatsResponse{
		RangeDays:     in.RangeDays,
		GeneratedAt:   in.GeneratedAt,
		IssueStatus:   in.IssueStatus,
		IssuePriority: in.IssuePriority,
		Throughput:    in.Throughput,
		CLIVersions:   in.CLIVersions,
	}
}

// GetSvcStats is the service-token twin of GetAdminStats on the same cache
// and computation, trimmed to non-identity aggregates.
func (h *Handler) GetSvcStats(w http.ResponseWriter, r *http.Request) {
	if !h.requireSvcToken(w, r) {
		return
	}
	days := adminUsageParseDays(r.URL.Query().Get("days"))

	adminStatsCache.mu.Lock()
	if entry, hit := adminStatsCache.entries[days]; hit && time.Now().Before(entry.expiresAt) {
		adminStatsCache.mu.Unlock()
		writeJSON(w, http.StatusOK, trimSvcStats(entry.payload))
		return
	}
	adminStatsCache.mu.Unlock()

	payload, err := h.computeAdminStats(r.Context(), days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to compute stats")
		return
	}

	adminStatsCache.mu.Lock()
	adminStatsCache.entries[days] = adminStatsCacheEntry{
		payload:   payload,
		expiresAt: time.Now().Add(adminUsageCacheTTL),
	}
	adminStatsCache.mu.Unlock()

	writeJSON(w, http.StatusOK, trimSvcStats(payload))
}
