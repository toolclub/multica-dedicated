package handler

// Instance-wide usage analytics for the super-admin console (Seeyon
// customization).
//
// DESIGN CONSTRAINT: this file adds statistics WITHOUT changing any product
// code, schema, or write path, so upstream Multica merges stay trivial. It is
// pure read-only derivation over tables that already exist:
//
//   - task_usage_hourly   tokens / cost / provider / model (already rolled up,
//                         carries workspace_id, agent_id, runtime_id)
//   - agent_task_queue    terminal task counts, run time, failures
//   - client_usage_daily  instance DAU, client type, OS, version (already global)
//   - user / workspace / issue / agent / chat_message  growth series
//
// That deliberately replaces the originally-considered "event sink" aspect:
// every number the big screen needs is already persisted somewhere, so no
// RecordEvent hook, no instance_event_daily table, no migrations, and no
// scheduler change are required.
//
// Cost is reported in `cost_usd_ticks` (1e-10 USD, the provider's own price)
// and formatted on the client, so no precision is lost in transit.
//
// Day buckets are UTC. An instance-wide screen has no single meaningful
// viewer timezone, and UTC makes the numbers reproducible across operators.
//
// Access: requireSuperAdmin on every request.
//
// Caching: the growth series scan base tables that have no instance-wide
// created_at index, so results are memoized in-process for
// adminUsageCacheTTL. The cache is instance-scoped (not per admin), which is
// correct because the payload contains no per-viewer data.

import (
	"context"
	"math"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"
)

const (
	adminUsageDefaultDays = 30
	adminUsageMaxDays     = 365
	adminUsageCacheTTL    = 60 * time.Second
	adminUsageTopN        = 10
)

type AdminUsageKpis struct {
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
	ActiveWorkspaces int64   `json:"active_workspaces"`
	ActiveUsers      int64   `json:"active_users"`
	TotalWorkspaces  int64   `json:"total_workspaces"`
	TotalUsers       int64   `json:"total_users"`
	TotalIssues      int64   `json:"total_issues"`
	TotalAgents      int64   `json:"total_agents"`
	TotalRuntimes    int64   `json:"total_runtimes"`
	OnlineRuntimes   int64   `json:"online_runtimes"`
}

type AdminUsageTrendPoint struct {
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

type AdminUsageGrowthPoint struct {
	Date         string `json:"date"`
	Signups      int64  `json:"signups"`
	Workspaces   int64  `json:"workspaces"`
	Issues       int64  `json:"issues"`
	Agents       int64  `json:"agents"`
	ChatMessages int64  `json:"chat_messages"`
}

type AdminUsageFailureRow struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

type AdminUsageWorkspaceRow struct {
	WorkspaceID    string `json:"workspace_id"`
	Name           string `json:"name"`
	Slug           string `json:"slug"`
	Tasks          int64  `json:"tasks"`
	RuntimeSeconds int64  `json:"runtime_seconds"`
	P50Seconds     int64  `json:"p50_seconds"`
	P95Seconds     int64  `json:"p95_seconds"`
	AvgWaitSeconds int64  `json:"avg_wait_seconds"`
	CostUsdTicks   int64  `json:"cost_usd_ticks"`
	TotalTokens    int64  `json:"total_tokens"`
}

type AdminUsageAgentRow struct {
	AgentID        string `json:"agent_id"`
	Name           string `json:"name"`
	WorkspaceName  string `json:"workspace_name"`
	Tasks          int64  `json:"tasks"`
	RuntimeSeconds int64  `json:"runtime_seconds"`
	P50Seconds     int64  `json:"p50_seconds"`
	P95Seconds     int64  `json:"p95_seconds"`
	AvgWaitSeconds int64  `json:"avg_wait_seconds"`
	CostUsdTicks   int64  `json:"cost_usd_ticks"`
	TotalTokens    int64  `json:"total_tokens"`
}

type AdminUsageRuntimeRow struct {
	RuntimeID      string `json:"runtime_id"`
	Name           string `json:"name"`
	Provider       string `json:"provider"`
	WorkspaceName  string `json:"workspace_name"`
	Tasks          int64  `json:"tasks"`
	RuntimeSeconds int64  `json:"runtime_seconds"`
	P50Seconds     int64  `json:"p50_seconds"`
	P95Seconds     int64  `json:"p95_seconds"`
	AvgWaitSeconds int64  `json:"avg_wait_seconds"`
	CostUsdTicks   int64  `json:"cost_usd_ticks"`
	TotalTokens    int64  `json:"total_tokens"`
}

// AdminUsageProjectRow is the project dimension. Tasks/runtime/latency come from
// agent_task_queue joined through issue.project_id; cost/tokens come from
// task_usage_hourly.project_id (both roll up the same attribution).
type AdminUsageProjectRow struct {
	ProjectID      string `json:"project_id"`
	Name           string `json:"name"`
	WorkspaceName  string `json:"workspace_name"`
	Tasks          int64  `json:"tasks"`
	RuntimeSeconds int64  `json:"runtime_seconds"`
	P50Seconds     int64  `json:"p50_seconds"`
	P95Seconds     int64  `json:"p95_seconds"`
	AvgWaitSeconds int64  `json:"avg_wait_seconds"`
	CostUsdTicks   int64  `json:"cost_usd_ticks"`
	TotalTokens    int64  `json:"total_tokens"`
}

// AdminUsageActive is the usage/retention block. "Active" means at least one
// client_usage_daily row for that user on the day. Retention7d is a rolling
// week-over-week measure: of the users active in the prior 7-day window, the
// share that also came back in the most recent 7-day window.
type AdminUsageActive struct {
	DAU            int64   `json:"dau"`
	WAU            int64   `json:"wau"`
	MAU            int64   `json:"mau"`
	PrevWeekUsers  int64   `json:"prev_week_users"`
	ReturningUsers int64   `json:"returning_users"`
	Retention7d    float64 `json:"retention_7d"`
}

// AdminUsageBudget is the month-to-date cost against the operator-configured
// monthly budget (instance config `usage_monthly_budget_usd`). Configured is
// false (and the rest zero) when no budget is set.
type AdminUsageBudget struct {
	Configured       bool    `json:"configured"`
	MonthlyUsdTicks  int64   `json:"monthly_usd_ticks"`
	MonthToDateTicks int64   `json:"month_to_date_ticks"`
	OverageTicks     int64   `json:"overage_ticks"`
	UsedFraction     float64 `json:"used_fraction"`
}

// adminUsageTaskStats is the per-id aggregate the leaderboard rows merge in:
// terminal-task count, total wall-clock run time, p50/p95 run time, and the
// average wait between a task being dispatched (or created) and starting.
type adminUsageTaskStats struct {
	Tasks          int64
	RuntimeSeconds int64
	P50Seconds     int64
	P95Seconds     int64
	AvgWaitSeconds int64
}

type AdminUsageModelRow struct {
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	CostUsdTicks int64  `json:"cost_usd_ticks"`
	TotalTokens  int64  `json:"total_tokens"`
}

type AdminUsageClientPoint struct {
	Date    string `json:"date"`
	Web     int64  `json:"web"`
	Desktop int64  `json:"desktop"`
}

type AdminUsageBreakdownRow struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

type AdminUsageClients struct {
	Daily    []AdminUsageClientPoint  `json:"daily"`
	OS       []AdminUsageBreakdownRow `json:"os"`
	Versions []AdminUsageBreakdownRow `json:"versions"`
}

type AdminUsageRuntimeProviderRow struct {
	Provider string `json:"provider"`
	Total    int64  `json:"total"`
	Online   int64  `json:"online"`
}

type AdminUsageResponse struct {
	RangeDays      int                            `json:"range_days"`
	GeneratedAt    string                         `json:"generated_at"`
	Kpis           AdminUsageKpis                 `json:"kpis"`
	Trend          []AdminUsageTrendPoint         `json:"trend"`
	Growth         []AdminUsageGrowthPoint        `json:"growth"`
	FailureReasons []AdminUsageFailureRow         `json:"failure_reasons"`
	ByWorkspace    []AdminUsageWorkspaceRow       `json:"by_workspace"`
	ByAgent        []AdminUsageAgentRow           `json:"by_agent"`
	ByRuntime      []AdminUsageRuntimeRow         `json:"by_runtime"`
	ByProject      []AdminUsageProjectRow         `json:"by_project"`
	ByModel        []AdminUsageModelRow           `json:"by_model"`
	Clients        AdminUsageClients              `json:"clients"`
	RuntimeFleet   []AdminUsageRuntimeProviderRow `json:"runtime_fleet"`
	Active         AdminUsageActive               `json:"active"`
	Budget         AdminUsageBudget               `json:"budget"`
}

type adminUsageCacheEntry struct {
	payload   AdminUsageResponse
	expiresAt time.Time
}

var adminUsageCache = struct {
	mu      sync.Mutex
	entries map[int]adminUsageCacheEntry
}{entries: make(map[int]adminUsageCacheEntry)}

func adminUsageParseDays(raw string) int {
	days, err := strconv.Atoi(raw)
	if err != nil || days <= 0 {
		return adminUsageDefaultDays
	}
	if days > adminUsageMaxDays {
		return adminUsageMaxDays
	}
	return days
}

func adminUsageDay(t time.Time) string { return t.UTC().Format("2006-01-02") }

// GetAdminUsage returns the whole platform-usage payload in one response, so a
// big-screen client refreshes with a single request. Super-admin only.
func (h *Handler) GetAdminUsage(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}
	days := adminUsageParseDays(r.URL.Query().Get("days"))

	adminUsageCache.mu.Lock()
	if entry, hit := adminUsageCache.entries[days]; hit && time.Now().Before(entry.expiresAt) {
		adminUsageCache.mu.Unlock()
		writeJSON(w, http.StatusOK, entry.payload)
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

	writeJSON(w, http.StatusOK, payload)
}

func (h *Handler) computeAdminUsage(ctx context.Context, days int) (AdminUsageResponse, error) {
	since := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	sinceDate := since

	resp := AdminUsageResponse{
		RangeDays:      days,
		GeneratedAt:    time.Now().UTC().Format(time.RFC3339),
		Trend:          []AdminUsageTrendPoint{},
		Growth:         []AdminUsageGrowthPoint{},
		FailureReasons: []AdminUsageFailureRow{},
		ByWorkspace:    []AdminUsageWorkspaceRow{},
		ByAgent:        []AdminUsageAgentRow{},
		ByRuntime:      []AdminUsageRuntimeRow{},
		ByProject:      []AdminUsageProjectRow{},
		ByModel:        []AdminUsageModelRow{},
		Clients: AdminUsageClients{
			Daily:    []AdminUsageClientPoint{},
			OS:       []AdminUsageBreakdownRow{},
			Versions: []AdminUsageBreakdownRow{},
		},
		RuntimeFleet: []AdminUsageRuntimeProviderRow{},
	}

	// --- Window totals (instance counters) ---
	if err := h.DB.QueryRow(ctx, adminUsageCountsSQL, since, sinceDate).Scan(
		&resp.Kpis.ActiveWorkspaces,
		&resp.Kpis.ActiveUsers,
		&resp.Kpis.TotalWorkspaces,
		&resp.Kpis.TotalUsers,
		&resp.Kpis.TotalIssues,
		&resp.Kpis.TotalAgents,
		&resp.Kpis.TotalRuntimes,
		&resp.Kpis.OnlineRuntimes,
	); err != nil {
		return resp, err
	}

	// --- Daily trend: run time / tasks / failures, then tokens / cost ---
	trend := map[string]*AdminUsageTrendPoint{}
	touch := func(day string) *AdminUsageTrendPoint {
		if point, ok := trend[day]; ok {
			return point
		}
		point := &AdminUsageTrendPoint{Date: day}
		trend[day] = point
		return point
	}

	taskRows, err := h.DB.Query(ctx, adminUsageTrendTasksSQL, since)
	if err != nil {
		return resp, err
	}
	for taskRows.Next() {
		var (
			day   time.Time
			tasks int64
			fails int64
			secs  int64
		)
		if err := taskRows.Scan(&day, &tasks, &fails, &secs); err != nil {
			taskRows.Close()
			return resp, err
		}
		point := touch(adminUsageDay(day))
		point.Tasks = tasks
		point.Failures = fails
		point.RuntimeSeconds = secs
	}
	taskRows.Close()
	if err := taskRows.Err(); err != nil {
		return resp, err
	}

	usageRows, err := h.DB.Query(ctx, adminUsageTrendUsageSQL, since)
	if err != nil {
		return resp, err
	}
	for usageRows.Next() {
		var (
			day                                        time.Time
			input, output, cacheRead, cacheWrite, cost int64
		)
		if err := usageRows.Scan(&day, &input, &output, &cacheRead, &cacheWrite, &cost); err != nil {
			usageRows.Close()
			return resp, err
		}
		point := touch(adminUsageDay(day))
		point.InputTokens = input
		point.OutputTokens = output
		point.CacheReadTokens = cacheRead
		point.CacheWriteTokens = cacheWrite
		point.CostUsdTicks = cost
	}
	usageRows.Close()
	if err := usageRows.Err(); err != nil {
		return resp, err
	}

	trendDates := make([]string, 0, len(trend))
	for day := range trend {
		trendDates = append(trendDates, day)
	}
	sort.Strings(trendDates)
	for _, day := range trendDates {
		point := trend[day]
		resp.Trend = append(resp.Trend, *point)
		resp.Kpis.Tasks += point.Tasks
		resp.Kpis.Failures += point.Failures
		resp.Kpis.RuntimeSeconds += point.RuntimeSeconds
		resp.Kpis.CostUsdTicks += point.CostUsdTicks
		resp.Kpis.InputTokens += point.InputTokens
		resp.Kpis.OutputTokens += point.OutputTokens
		resp.Kpis.CacheReadTokens += point.CacheReadTokens
		resp.Kpis.CacheWriteTokens += point.CacheWriteTokens
	}
	resp.Kpis.TotalTokens = resp.Kpis.InputTokens + resp.Kpis.OutputTokens +
		resp.Kpis.CacheReadTokens + resp.Kpis.CacheWriteTokens
	if resp.Kpis.Tasks > 0 {
		resp.Kpis.FailRate = float64(resp.Kpis.Failures) / float64(resp.Kpis.Tasks)
	}

	// --- Growth series ---
	growthRows, err := h.DB.Query(ctx, adminUsageGrowthSQL, since)
	if err != nil {
		return resp, err
	}
	for growthRows.Next() {
		var (
			day                 time.Time
			signups, ws, issues int64
			agents, messages    int64
		)
		if err := growthRows.Scan(&day, &signups, &ws, &issues, &agents, &messages); err != nil {
			growthRows.Close()
			return resp, err
		}
		resp.Growth = append(resp.Growth, AdminUsageGrowthPoint{
			Date:         adminUsageDay(day),
			Signups:      signups,
			Workspaces:   ws,
			Issues:       issues,
			Agents:       agents,
			ChatMessages: messages,
		})
	}
	growthRows.Close()
	if err := growthRows.Err(); err != nil {
		return resp, err
	}

	// --- Failure reasons ---
	failureRows, err := h.DB.Query(ctx, adminUsageFailuresSQL, since)
	if err != nil {
		return resp, err
	}
	for failureRows.Next() {
		var (
			reason string
			count  int64
		)
		if err := failureRows.Scan(&reason, &count); err != nil {
			failureRows.Close()
			return resp, err
		}
		resp.FailureReasons = append(resp.FailureReasons, AdminUsageFailureRow{Reason: reason, Count: count})
	}
	failureRows.Close()
	if err := failureRows.Err(); err != nil {
		return resp, err
	}

	// --- Workspace leaderboard (ranked by cost) ---
	byWorkspace, wsIDs, err := h.adminUsageWorkspaces(ctx, since)
	if err != nil {
		return resp, err
	}
	resp.ByWorkspace = byWorkspace
	if len(wsIDs) > 0 {
		stats, err := h.adminUsageTaskTotals(ctx, since, adminUsageWorkspaceTaskTotalsSQL, wsIDs)
		if err != nil {
			return resp, err
		}
		for i := range resp.ByWorkspace {
			applyAdminUsageTaskStats(&resp.ByWorkspace[i].Tasks, &resp.ByWorkspace[i].RuntimeSeconds,
				&resp.ByWorkspace[i].P50Seconds, &resp.ByWorkspace[i].P95Seconds,
				&resp.ByWorkspace[i].AvgWaitSeconds, stats[resp.ByWorkspace[i].WorkspaceID])
		}
	}

	// --- Agent leaderboard (ranked by run time) ---
	byAgent, agentIDs, err := h.adminUsageAgents(ctx, since)
	if err != nil {
		return resp, err
	}
	resp.ByAgent = byAgent
	if len(agentIDs) > 0 {
		stats, err := h.adminUsageTaskTotals(ctx, since, adminUsageAgentTaskTotalsSQL, agentIDs)
		if err != nil {
			return resp, err
		}
		for i := range resp.ByAgent {
			applyAdminUsageTaskStats(&resp.ByAgent[i].Tasks, &resp.ByAgent[i].RuntimeSeconds,
				&resp.ByAgent[i].P50Seconds, &resp.ByAgent[i].P95Seconds,
				&resp.ByAgent[i].AvgWaitSeconds, stats[resp.ByAgent[i].AgentID])
		}
	}

	// --- Runtime leaderboard ---
	byRuntime, runtimeIDs, err := h.adminUsageRuntimes(ctx, since)
	if err != nil {
		return resp, err
	}
	resp.ByRuntime = byRuntime
	if len(runtimeIDs) > 0 {
		stats, err := h.adminUsageTaskTotals(ctx, since, adminUsageRuntimeTaskTotalsSQL, runtimeIDs)
		if err != nil {
			return resp, err
		}
		for i := range resp.ByRuntime {
			applyAdminUsageTaskStats(&resp.ByRuntime[i].Tasks, &resp.ByRuntime[i].RuntimeSeconds,
				&resp.ByRuntime[i].P50Seconds, &resp.ByRuntime[i].P95Seconds,
				&resp.ByRuntime[i].AvgWaitSeconds, stats[resp.ByRuntime[i].RuntimeID])
		}
	}

	// --- Project leaderboard ---
	byProject, projectIDs, err := h.adminUsageProjects(ctx, since)
	if err != nil {
		return resp, err
	}
	resp.ByProject = byProject
	if len(projectIDs) > 0 {
		stats, err := h.adminUsageTaskTotals(ctx, since, adminUsageProjectTaskTotalsSQL, projectIDs)
		if err != nil {
			return resp, err
		}
		for i := range resp.ByProject {
			applyAdminUsageTaskStats(&resp.ByProject[i].Tasks, &resp.ByProject[i].RuntimeSeconds,
				&resp.ByProject[i].P50Seconds, &resp.ByProject[i].P95Seconds,
				&resp.ByProject[i].AvgWaitSeconds, stats[resp.ByProject[i].ProjectID])
		}
	}

	// --- Active users + rolling weekly retention ---
	active, err := h.adminUsageActive(ctx)
	if err != nil {
		return resp, err
	}
	resp.Active = active

	// --- Cost budget / overage (instance config) ---
	budget, err := h.adminUsageBudget(ctx)
	if err != nil {
		return resp, err
	}
	resp.Budget = budget

	// --- Model leaderboard ---
	modelRows, err := h.DB.Query(ctx, adminUsageByModelSQL, since, adminUsageTopN)
	if err != nil {
		return resp, err
	}
	for modelRows.Next() {
		var row AdminUsageModelRow
		if err := modelRows.Scan(&row.Provider, &row.Model, &row.CostUsdTicks, &row.TotalTokens); err != nil {
			modelRows.Close()
			return resp, err
		}
		resp.ByModel = append(resp.ByModel, row)
	}
	modelRows.Close()
	if err := modelRows.Err(); err != nil {
		return resp, err
	}

	// --- Client fleet ---
	if err := h.adminUsageClients(ctx, sinceDate, &resp.Clients); err != nil {
		return resp, err
	}

	// --- Runtime fleet by provider ---
	fleetRows, err := h.DB.Query(ctx, adminUsageRuntimeFleetSQL)
	if err != nil {
		return resp, err
	}
	for fleetRows.Next() {
		var row AdminUsageRuntimeProviderRow
		if err := fleetRows.Scan(&row.Provider, &row.Total, &row.Online); err != nil {
			fleetRows.Close()
			return resp, err
		}
		resp.RuntimeFleet = append(resp.RuntimeFleet, row)
	}
	fleetRows.Close()
	if err := fleetRows.Err(); err != nil {
		return resp, err
	}

	return resp, nil
}

func (h *Handler) adminUsageWorkspaces(ctx context.Context, since time.Time) ([]AdminUsageWorkspaceRow, []string, error) {
	rows, err := h.DB.Query(ctx, adminUsageByWorkspaceSQL, since, adminUsageTopN)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	out := []AdminUsageWorkspaceRow{}
	ids := []string{}
	for rows.Next() {
		var row AdminUsageWorkspaceRow
		if err := rows.Scan(&row.WorkspaceID, &row.Name, &row.Slug, &row.CostUsdTicks, &row.TotalTokens); err != nil {
			return nil, nil, err
		}
		out = append(out, row)
		ids = append(ids, row.WorkspaceID)
	}
	return out, ids, rows.Err()
}

func (h *Handler) adminUsageAgents(ctx context.Context, since time.Time) ([]AdminUsageAgentRow, []string, error) {
	rows, err := h.DB.Query(ctx, adminUsageByAgentSQL, since, adminUsageTopN)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	out := []AdminUsageAgentRow{}
	ids := []string{}
	for rows.Next() {
		var row AdminUsageAgentRow
		if err := rows.Scan(&row.AgentID, &row.Name, &row.WorkspaceName, &row.CostUsdTicks, &row.TotalTokens, &row.RuntimeSeconds); err != nil {
			return nil, nil, err
		}
		out = append(out, row)
		ids = append(ids, row.AgentID)
	}
	return out, ids, rows.Err()
}

func (h *Handler) adminUsageRuntimes(ctx context.Context, since time.Time) ([]AdminUsageRuntimeRow, []string, error) {
	rows, err := h.DB.Query(ctx, adminUsageByRuntimeSQL, since, adminUsageTopN)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	out := []AdminUsageRuntimeRow{}
	ids := []string{}
	for rows.Next() {
		var row AdminUsageRuntimeRow
		if err := rows.Scan(&row.RuntimeID, &row.Name, &row.Provider, &row.WorkspaceName, &row.CostUsdTicks, &row.TotalTokens); err != nil {
			return nil, nil, err
		}
		out = append(out, row)
		ids = append(ids, row.RuntimeID)
	}
	return out, ids, rows.Err()
}

// adminUsageProjects returns the project leaderboard (ranked by cost) and the
// project ids that drive the per-project task stats query.
func (h *Handler) adminUsageProjects(ctx context.Context, since time.Time) ([]AdminUsageProjectRow, []string, error) {
	rows, err := h.DB.Query(ctx, adminUsageByProjectSQL, since, adminUsageTopN)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	out := []AdminUsageProjectRow{}
	ids := []string{}
	for rows.Next() {
		var row AdminUsageProjectRow
		if err := rows.Scan(&row.ProjectID, &row.Name, &row.WorkspaceName, &row.CostUsdTicks, &row.TotalTokens); err != nil {
			return nil, nil, err
		}
		out = append(out, row)
		ids = append(ids, row.ProjectID)
	}
	return out, ids, rows.Err()
}

// adminUsageActive computes the active-user block and the rolling week-over-week
// retention from client_usage_daily (already an instance-global per-day table).
func (h *Handler) adminUsageActive(ctx context.Context) (AdminUsageActive, error) {
	var out AdminUsageActive
	if err := h.DB.QueryRow(ctx, adminUsageActiveSQL).Scan(
		&out.DAU, &out.WAU, &out.MAU, &out.PrevWeekUsers, &out.ReturningUsers,
	); err != nil {
		return out, err
	}
	out.Retention7d = adminUsageRetention(out.PrevWeekUsers, out.ReturningUsers)
	return out, nil
}

// adminUsageRetention is the share of prior-window users who came back. Zero
// (not NaN) when the prior window had no users.
func adminUsageRetention(prevWeekUsers, returningUsers int64) float64 {
	if prevWeekUsers <= 0 {
		return 0
	}
	return float64(returningUsers) / float64(prevWeekUsers)
}

// adminUsageUsdToTicks converts whole US dollars to cost_usd_ticks (1e-10 USD).
func adminUsageUsdToTicks(usd float64) int64 {
	if usd <= 0 {
		return 0
	}
	return int64(math.Round(usd * 1e10))
}

// adminUsageBudget reads the operator-configured monthly cost budget from the
// runtime-editable instance config and compares it with month-to-date spend.
// With no budget set it returns the zero value and skips the query.
func (h *Handler) adminUsageBudget(ctx context.Context) (AdminUsageBudget, error) {
	var out AdminUsageBudget
	overrides := h.loadInstanceConfigOverrides(ctx)
	if overrides.UsageMonthlyBudgetUSD == nil || *overrides.UsageMonthlyBudgetUSD <= 0 {
		return out, nil
	}
	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	var monthToDate int64
	if err := h.DB.QueryRow(ctx, adminUsageMonthToDateCostSQL, monthStart).Scan(&monthToDate); err != nil {
		return out, err
	}
	budgetTicks := adminUsageUsdToTicks(*overrides.UsageMonthlyBudgetUSD)
	out.Configured = true
	out.MonthlyUsdTicks = budgetTicks
	out.MonthToDateTicks = monthToDate
	if monthToDate > budgetTicks {
		out.OverageTicks = monthToDate - budgetTicks
	}
	if budgetTicks > 0 {
		out.UsedFraction = float64(monthToDate) / float64(budgetTicks)
	}
	return out, nil
}

// applyAdminUsageTaskStats copies an aggregate into a leaderboard row.
func applyAdminUsageTaskStats(
	tasks, runtime, p50, p95, wait *int64,
	stats adminUsageTaskStats,
) {
	*tasks = stats.Tasks
	*runtime = stats.RuntimeSeconds
	*p50 = stats.P50Seconds
	*p95 = stats.P95Seconds
	*wait = stats.AvgWaitSeconds
}

// adminUsageTaskTotals runs one of the *_task_totals queries, which group
// terminal tasks by the given id column restricted to the leaderboard ids.
// Every query returns (id, tasks, runtime_seconds, p50_seconds, p95_seconds,
// avg_wait_seconds).
func (h *Handler) adminUsageTaskTotals(
	ctx context.Context,
	since time.Time,
	sql string,
	ids []string,
) (map[string]adminUsageTaskStats, error) {
	rows, err := h.DB.Query(ctx, sql, since, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	stats := make(map[string]adminUsageTaskStats, len(ids))
	for rows.Next() {
		var (
			id string
			s  adminUsageTaskStats
		)
		if err := rows.Scan(&id, &s.Tasks, &s.RuntimeSeconds, &s.P50Seconds, &s.P95Seconds, &s.AvgWaitSeconds); err != nil {
			return nil, err
		}
		stats[id] = s
	}
	return stats, rows.Err()
}

func (h *Handler) adminUsageClients(ctx context.Context, sinceDate time.Time, out *AdminUsageClients) error {
	dailyRows, err := h.DB.Query(ctx, adminUsageClientDailySQL, sinceDate)
	if err != nil {
		return err
	}
	for dailyRows.Next() {
		var (
			day  time.Time
			kind string
			n    int64
		)
		if err := dailyRows.Scan(&day, &kind, &n); err != nil {
			dailyRows.Close()
			return err
		}
		key := adminUsageDay(day)
		index := -1
		for i := range out.Daily {
			if out.Daily[i].Date == key {
				index = i
				break
			}
		}
		if index == -1 {
			out.Daily = append(out.Daily, AdminUsageClientPoint{Date: key})
			index = len(out.Daily) - 1
		}
		switch kind {
		case "web":
			out.Daily[index].Web = n
		case "desktop":
			out.Daily[index].Desktop = n
		}
	}
	dailyRows.Close()
	if err := dailyRows.Err(); err != nil {
		return err
	}

	for _, spec := range []struct {
		sql  string
		dest *[]AdminUsageBreakdownRow
	}{
		{adminUsageClientOSSQL, &out.OS},
		{adminUsageClientVersionSQL, &out.Versions},
	} {
		rows, err := h.DB.Query(ctx, spec.sql, sinceDate, adminUsageTopN)
		if err != nil {
			return err
		}
		for rows.Next() {
			var row AdminUsageBreakdownRow
			if err := rows.Scan(&row.Key, &row.Count); err != nil {
				rows.Close()
				return err
			}
			*spec.dest = append(*spec.dest, row)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// --- SQL ---------------------------------------------------------------------
// All queries are UTC-day bucketed and take a `since` timestamptz (or date for
// client_usage_daily). Identifier columns are cast to text so scanning never
// depends on the uuid codec.

const adminUsageCountsSQL = `
SELECT
  (SELECT COUNT(DISTINCT workspace_id) FROM task_usage_hourly WHERE bucket_hour >= $1),
  (SELECT COUNT(DISTINCT user_id) FROM client_usage_daily WHERE activity_date >= $2::date),
  (SELECT COUNT(*) FROM workspace),
  (SELECT COUNT(*) FROM "user"),
  (SELECT COUNT(*) FROM issue),
  (SELECT COUNT(*) FROM agent WHERE archived_at IS NULL),
  (SELECT COUNT(*) FROM agent_runtime),
  (SELECT COUNT(*) FROM agent_runtime WHERE status = 'online')`

const adminUsageTrendTasksSQL = `
SELECT DATE(completed_at) AS day,
       COUNT(*)::bigint AS tasks,
       COUNT(*) FILTER (WHERE status = 'failed')::bigint AS failures,
       COALESCE(SUM(EXTRACT(EPOCH FROM (completed_at - started_at)))::bigint, 0) AS runtime_seconds
FROM agent_task_queue
WHERE status IN ('completed', 'failed', 'cancelled')
  AND started_at IS NOT NULL
  AND completed_at IS NOT NULL
  AND completed_at >= $1
GROUP BY 1
ORDER BY 1`

const adminUsageTrendUsageSQL = `
SELECT DATE(bucket_hour) AS day,
       COALESCE(SUM(input_tokens), 0)::bigint,
       COALESCE(SUM(output_tokens), 0)::bigint,
       COALESCE(SUM(cache_read_tokens), 0)::bigint,
       COALESCE(SUM(cache_write_tokens), 0)::bigint,
       COALESCE(SUM(cost_usd_ticks), 0)::bigint
FROM task_usage_hourly
WHERE bucket_hour >= $1
GROUP BY 1
ORDER BY 1`

const adminUsageGrowthSQL = `
SELECT day,
       COALESCE(SUM(signups), 0)::bigint,
       COALESCE(SUM(workspaces), 0)::bigint,
       COALESCE(SUM(issues), 0)::bigint,
       COALESCE(SUM(agents), 0)::bigint,
       COALESCE(SUM(chat_messages), 0)::bigint
FROM (
    SELECT DATE(created_at) AS day, COUNT(*)::bigint AS signups, 0::bigint AS workspaces, 0::bigint AS issues, 0::bigint AS agents, 0::bigint AS chat_messages
    FROM "user" WHERE created_at >= $1 GROUP BY 1
    UNION ALL
    SELECT DATE(created_at), 0::bigint, COUNT(*)::bigint, 0::bigint, 0::bigint, 0::bigint
    FROM workspace WHERE created_at >= $1 GROUP BY 1
    UNION ALL
    SELECT DATE(created_at), 0::bigint, 0::bigint, COUNT(*)::bigint, 0::bigint, 0::bigint
    FROM issue WHERE created_at >= $1 GROUP BY 1
    UNION ALL
    SELECT DATE(created_at), 0::bigint, 0::bigint, 0::bigint, COUNT(*)::bigint, 0::bigint
    FROM agent WHERE created_at >= $1 GROUP BY 1
    UNION ALL
    SELECT DATE(created_at), 0::bigint, 0::bigint, 0::bigint, 0::bigint, COUNT(*)::bigint
    FROM chat_message WHERE created_at >= $1 GROUP BY 1
) g
GROUP BY day
ORDER BY day`

const adminUsageFailuresSQL = `
SELECT COALESCE(NULLIF(failure_reason, ''), 'unclassified') AS reason, COUNT(*)::bigint
FROM agent_task_queue
WHERE status = 'failed' AND completed_at IS NOT NULL AND completed_at >= $1
GROUP BY 1
ORDER BY 2 DESC
LIMIT 20`

const adminUsageByWorkspaceSQL = `
SELECT h.workspace_id::text, w.name, w.slug,
       COALESCE(SUM(h.cost_usd_ticks), 0)::bigint AS cost_usd_ticks,
       COALESCE(SUM(h.input_tokens + h.output_tokens + h.cache_read_tokens + h.cache_write_tokens), 0)::bigint AS total_tokens
FROM task_usage_hourly h
JOIN workspace w ON w.id = h.workspace_id
WHERE h.bucket_hour >= $1
GROUP BY 1, 2, 3
ORDER BY total_tokens DESC
LIMIT $2`

// adminUsageLatencyColumns is the shared aggregate tail for the *_task_totals
// queries: p50/p95 run time and the average queue wait, all in whole seconds.
// Queue wait is measured from dispatch (falling back to creation for tasks that
// were never explicitly dispatched) to start, clamped at zero for clock skew.
const adminUsageLatencyColumns = `
       COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at))::double precision)::bigint, 0),
       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at))::double precision)::bigint, 0),
       COALESCE(AVG(GREATEST(EXTRACT(EPOCH FROM (atq.started_at - COALESCE(atq.dispatched_at, atq.created_at))), 0))::bigint, 0)`

const adminUsageWorkspaceTaskTotalsSQL = `
SELECT a.workspace_id::text,
       COUNT(*)::bigint,
       COALESCE(SUM(EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at)))::bigint, 0),` + adminUsageLatencyColumns + `
FROM agent_task_queue atq
JOIN agent a ON a.id = atq.agent_id
WHERE atq.status IN ('completed', 'failed', 'cancelled')
  AND atq.started_at IS NOT NULL
  AND atq.completed_at IS NOT NULL
  AND atq.completed_at >= $1
  AND a.workspace_id::text = ANY($2)
GROUP BY 1`

const adminUsageByAgentSQL = `
WITH rt AS (
    SELECT atq.agent_id::text AS agent_id,
           COALESCE(SUM(EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at)))::bigint, 0) AS runtime_seconds
    FROM agent_task_queue atq
    WHERE atq.status IN ('completed', 'failed', 'cancelled')
      AND atq.started_at IS NOT NULL
      AND atq.completed_at IS NOT NULL
      AND atq.completed_at >= $1
    GROUP BY 1
)
SELECT h.agent_id::text, a.name, w.name AS workspace_name,
       COALESCE(SUM(h.cost_usd_ticks), 0)::bigint AS cost_usd_ticks,
       COALESCE(SUM(h.input_tokens + h.output_tokens + h.cache_read_tokens + h.cache_write_tokens), 0)::bigint AS total_tokens,
       COALESCE(MAX(rt.runtime_seconds), 0)::bigint AS runtime_seconds
FROM task_usage_hourly h
JOIN agent a ON a.id = h.agent_id
JOIN workspace w ON w.id = h.workspace_id
LEFT JOIN rt ON rt.agent_id = h.agent_id::text
WHERE h.bucket_hour >= $1
GROUP BY 1, 2, 3
ORDER BY runtime_seconds DESC
LIMIT $2`

const adminUsageAgentTaskTotalsSQL = `
SELECT atq.agent_id::text,
       COUNT(*)::bigint,
       COALESCE(SUM(EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at)))::bigint, 0),` + adminUsageLatencyColumns + `
FROM agent_task_queue atq
WHERE atq.status IN ('completed', 'failed', 'cancelled')
  AND atq.started_at IS NOT NULL
  AND atq.completed_at IS NOT NULL
  AND atq.completed_at >= $1
  AND atq.agent_id::text = ANY($2)
GROUP BY 1`

const adminUsageByRuntimeSQL = `
SELECT COALESCE(h.runtime_id::text, '') AS runtime_id,
       COALESCE(NULLIF(r.custom_name, ''), r.name, '') AS runtime_name,
       COALESCE(r.provider, '') AS provider,
       COALESCE(w.name, '') AS workspace_name,
       COALESCE(SUM(h.cost_usd_ticks), 0)::bigint AS cost_usd_ticks,
       COALESCE(SUM(h.input_tokens + h.output_tokens + h.cache_read_tokens + h.cache_write_tokens), 0)::bigint AS total_tokens
FROM task_usage_hourly h
LEFT JOIN agent_runtime r ON r.id = h.runtime_id
LEFT JOIN workspace w ON w.id = h.workspace_id
WHERE h.bucket_hour >= $1
GROUP BY 1, 2, 3, 4
ORDER BY total_tokens DESC
LIMIT $2`

const adminUsageRuntimeTaskTotalsSQL = `
SELECT COALESCE(atq.runtime_id::text, '') AS runtime_id,
       COUNT(*)::bigint,
       COALESCE(SUM(EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at)))::bigint, 0),` + adminUsageLatencyColumns + `
FROM agent_task_queue atq
WHERE atq.status IN ('completed', 'failed', 'cancelled')
  AND atq.started_at IS NOT NULL
  AND atq.completed_at IS NOT NULL
  AND atq.completed_at >= $1
  AND atq.runtime_id::text = ANY($2)
GROUP BY 1`

const adminUsageByProjectSQL = `
SELECT h.project_id::text,
       COALESCE(p.title, '') AS name,
       COALESCE(w.name, '') AS workspace_name,
       COALESCE(SUM(h.cost_usd_ticks), 0)::bigint AS cost_usd_ticks,
       COALESCE(SUM(h.input_tokens + h.output_tokens + h.cache_read_tokens + h.cache_write_tokens), 0)::bigint AS total_tokens
FROM task_usage_hourly h
LEFT JOIN project p ON p.id = h.project_id
LEFT JOIN workspace w ON w.id = h.workspace_id
WHERE h.bucket_hour >= $1
  AND h.project_id IS NOT NULL
GROUP BY 1, 2, 3
ORDER BY total_tokens DESC
LIMIT $2`

const adminUsageProjectTaskTotalsSQL = `
SELECT i.project_id::text,
       COUNT(*)::bigint,
       COALESCE(SUM(EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at)))::bigint, 0),` + adminUsageLatencyColumns + `
FROM agent_task_queue atq
JOIN issue i ON i.id = atq.issue_id
WHERE atq.status IN ('completed', 'failed', 'cancelled')
  AND atq.started_at IS NOT NULL
  AND atq.completed_at IS NOT NULL
  AND atq.completed_at >= $1
  AND i.project_id::text = ANY($2)
GROUP BY 1`

const adminUsageByModelSQL = `
SELECT LOWER(provider) AS provider, model,
       COALESCE(SUM(cost_usd_ticks), 0)::bigint AS cost_usd_ticks,
       COALESCE(SUM(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens), 0)::bigint AS total_tokens
FROM task_usage_hourly
WHERE bucket_hour >= $1
GROUP BY 1, 2
ORDER BY total_tokens DESC
LIMIT $2`

const adminUsageClientDailySQL = `
SELECT activity_date, client_type, COUNT(DISTINCT user_id)::bigint
FROM client_usage_daily
WHERE activity_date >= $1::date
GROUP BY 1, 2
ORDER BY 1`

const adminUsageClientOSSQL = `
SELECT COALESCE(NULLIF(os, ''), 'unknown') AS os, COUNT(DISTINCT user_id)::bigint
FROM client_usage_daily
WHERE activity_date >= $1::date
GROUP BY 1
ORDER BY 2 DESC
LIMIT $2`

const adminUsageClientVersionSQL = `
SELECT COALESCE(NULLIF(client_version, ''), 'unknown') AS version, COUNT(DISTINCT user_id)::bigint
FROM client_usage_daily
WHERE activity_date >= $1::date
GROUP BY 1
ORDER BY 2 DESC
LIMIT $2`

const adminUsageRuntimeFleetSQL = `
SELECT COALESCE(NULLIF(provider, ''), 'unknown') AS provider,
       COUNT(*)::bigint AS total,
       COUNT(*) FILTER (WHERE status = 'online')::bigint AS online
FROM agent_runtime
GROUP BY 1
ORDER BY 2 DESC
LIMIT 20`

// adminUsageActiveSQL returns (dau, wau, mau, previous-week users, retained
// users). "Active" = at least one client_usage_daily row that day. DAU anchors
// on the latest date that has any activity so an idle instance reads 0 rather
// than a stale nonzero.
const adminUsageActiveSQL = `
SELECT
  (SELECT COUNT(DISTINCT user_id) FROM client_usage_daily
     WHERE activity_date = (SELECT MAX(activity_date) FROM client_usage_daily)),
  (SELECT COUNT(DISTINCT user_id) FROM client_usage_daily
     WHERE activity_date >= (CURRENT_DATE - 7)),
  (SELECT COUNT(DISTINCT user_id) FROM client_usage_daily
     WHERE activity_date >= (CURRENT_DATE - 30)),
  (SELECT COUNT(DISTINCT user_id) FROM client_usage_daily
     WHERE activity_date >= (CURRENT_DATE - 14) AND activity_date < (CURRENT_DATE - 7)),
  (SELECT COUNT(DISTINCT c.user_id) FROM client_usage_daily c
     WHERE c.activity_date >= (CURRENT_DATE - 7)
       AND EXISTS (
         SELECT 1 FROM client_usage_daily p
         WHERE p.user_id = c.user_id
           AND p.activity_date >= (CURRENT_DATE - 14)
           AND p.activity_date < (CURRENT_DATE - 7)))`

const adminUsageMonthToDateCostSQL = `
SELECT COALESCE(SUM(cost_usd_ticks), 0)::bigint
FROM task_usage_hourly
WHERE bucket_hour >= $1`
