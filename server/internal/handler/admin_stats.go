package handler

// Instance-wide reporting aggregates for the super-admin statistics page
// (Seeyon customization).
//
// DESIGN CONSTRAINT: read-only derivation over tables that already exist, no
// schema change and no write path, so upstream merges stay trivial. This is the
// complement to admin_usage.go: usage answers "how much did the platform run",
// this answers "what does the platform's work look like" — issue backlog shape,
// daily throughput, who is producing the work, and which projects / clients are
// actually in use.
//
// Day buckets are UTC for reproducibility (same rationale as admin_usage.go).
// Access: requireSuperAdmin on every request. Results are memoized in-process
// for the same reason as the usage payload: the range scans have no
// instance-wide created_at index.

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"
)

const adminStatsTopN = 10

type AdminStatsCountRow struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

type AdminStatsDayPoint struct {
	Date     string `json:"date"`
	Issues   int64  `json:"issues_created"`
	Comments int64  `json:"comments"`
}

type AdminStatsCreatorRow struct {
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Issues   int64  `json:"issues"`
	Comments int64  `json:"comments"`
}

type AdminStatsProjectRow struct {
	ProjectID     string `json:"project_id"`
	Title         string `json:"title"`
	WorkspaceName string `json:"workspace_name"`
	Issues        int64  `json:"issues"`
	Done          int64  `json:"done"`
	Open          int64  `json:"open"`
}

type AdminStatsCLIRow struct {
	Version string `json:"version"`
	Count   int64  `json:"count"`
}

type AdminStatsResponse struct {
	RangeDays     int                    `json:"range_days"`
	GeneratedAt   string                 `json:"generated_at"`
	IssueStatus   []AdminStatsCountRow   `json:"issue_status"`
	IssuePriority []AdminStatsCountRow   `json:"issue_priority"`
	Throughput    []AdminStatsDayPoint   `json:"throughput"`
	TopCreators   []AdminStatsCreatorRow `json:"top_creators"`
	Projects      []AdminStatsProjectRow `json:"projects"`
	CLIVersions   []AdminStatsCLIRow     `json:"cli_versions"`
}

type adminStatsCacheEntry struct {
	payload   AdminStatsResponse
	expiresAt time.Time
}

var adminStatsCache = struct {
	mu      sync.Mutex
	entries map[int]adminStatsCacheEntry
}{entries: make(map[int]adminStatsCacheEntry)}

// GetAdminStats returns the platform-report payload in one response so the
// statistics page fetches once. Super-admin only.
func (h *Handler) GetAdminStats(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}
	days := adminUsageParseDays(r.URL.Query().Get("days"))

	adminStatsCache.mu.Lock()
	if entry, hit := adminStatsCache.entries[days]; hit && time.Now().Before(entry.expiresAt) {
		adminStatsCache.mu.Unlock()
		writeJSON(w, http.StatusOK, entry.payload)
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

	writeJSON(w, http.StatusOK, payload)
}

func (h *Handler) computeAdminStats(ctx context.Context, days int) (AdminStatsResponse, error) {
	since := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)

	resp := AdminStatsResponse{
		RangeDays:     days,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		IssueStatus:   []AdminStatsCountRow{},
		IssuePriority: []AdminStatsCountRow{},
		Throughput:    []AdminStatsDayPoint{},
		TopCreators:   []AdminStatsCreatorRow{},
		Projects:      []AdminStatsProjectRow{},
		CLIVersions:   []AdminStatsCLIRow{},
	}

	// --- Issue backlog shape (current snapshot, all-time) ---
	statusRows, err := h.DB.Query(ctx, adminStatsIssueStatusSQL)
	if err != nil {
		return resp, err
	}
	for statusRows.Next() {
		var row AdminStatsCountRow
		if err := statusRows.Scan(&row.Key, &row.Count); err != nil {
			statusRows.Close()
			return resp, err
		}
		resp.IssueStatus = append(resp.IssueStatus, row)
	}
	statusRows.Close()
	if err := statusRows.Err(); err != nil {
		return resp, err
	}

	priorityRows, err := h.DB.Query(ctx, adminStatsIssuePrioritySQL)
	if err != nil {
		return resp, err
	}
	for priorityRows.Next() {
		var row AdminStatsCountRow
		if err := priorityRows.Scan(&row.Key, &row.Count); err != nil {
			priorityRows.Close()
			return resp, err
		}
		resp.IssuePriority = append(resp.IssuePriority, row)
	}
	priorityRows.Close()
	if err := priorityRows.Err(); err != nil {
		return resp, err
	}

	// --- Daily throughput: issues opened and comments written ---
	throughput := map[string]*AdminStatsDayPoint{}
	touch := func(day string) *AdminStatsDayPoint {
		if point, ok := throughput[day]; ok {
			return point
		}
		point := &AdminStatsDayPoint{Date: day}
		throughput[day] = point
		return point
	}

	issueDayRows, err := h.DB.Query(ctx, adminStatsIssuesByDaySQL, since)
	if err != nil {
		return resp, err
	}
	for issueDayRows.Next() {
		var day time.Time
		var count int64
		if err := issueDayRows.Scan(&day, &count); err != nil {
			issueDayRows.Close()
			return resp, err
		}
		touch(adminUsageDay(day)).Issues = count
	}
	issueDayRows.Close()
	if err := issueDayRows.Err(); err != nil {
		return resp, err
	}

	commentDayRows, err := h.DB.Query(ctx, adminStatsCommentsByDaySQL, since)
	if err != nil {
		return resp, err
	}
	for commentDayRows.Next() {
		var day time.Time
		var count int64
		if err := commentDayRows.Scan(&day, &count); err != nil {
			commentDayRows.Close()
			return resp, err
		}
		touch(adminUsageDay(day)).Comments = count
	}
	commentDayRows.Close()
	if err := commentDayRows.Err(); err != nil {
		return resp, err
	}

	days0 := make([]string, 0, len(throughput))
	for day := range throughput {
		days0 = append(days0, day)
	}
	sort.Strings(days0)
	for _, day := range days0 {
		resp.Throughput = append(resp.Throughput, *throughput[day])
	}

	// --- Top contributors: issues opened + comments written in the window ---
	// Distinct placeholders ($1/$2/$3) so the bound argument count matches how
	// many $n tokens appear; reusing $1 for both rollups invites passing it
	// twice, which Postgres rejects.
	creatorRows, err := h.DB.Query(ctx, adminStatsTopCreatorsSQL, since, since, adminStatsTopN)
	if err != nil {
		return resp, err
	}
	for creatorRows.Next() {
		var row AdminStatsCreatorRow
		if err := creatorRows.Scan(&row.UserID, &row.Name, &row.Email, &row.Issues, &row.Comments); err != nil {
			creatorRows.Close()
			return resp, err
		}
		resp.TopCreators = append(resp.TopCreators, row)
	}
	creatorRows.Close()
	if err := creatorRows.Err(); err != nil {
		return resp, err
	}

	// --- Active projects in the window ---
	projectRows, err := h.DB.Query(ctx, adminStatsProjectsSQL, since, adminStatsTopN)
	if err != nil {
		return resp, err
	}
	for projectRows.Next() {
		var row AdminStatsProjectRow
		if err := projectRows.Scan(&row.ProjectID, &row.Title, &row.WorkspaceName, &row.Issues, &row.Done, &row.Open); err != nil {
			projectRows.Close()
			return resp, err
		}
		resp.Projects = append(resp.Projects, row)
	}
	projectRows.Close()
	if err := projectRows.Err(); err != nil {
		return resp, err
	}

	// --- Client version adoption across every registered runtime ---
	cliRows, err := h.DB.Query(ctx, adminStatsCLIVersionsSQL)
	if err != nil {
		return resp, err
	}
	for cliRows.Next() {
		var row AdminStatsCLIRow
		if err := cliRows.Scan(&row.Version, &row.Count); err != nil {
			cliRows.Close()
			return resp, err
		}
		resp.CLIVersions = append(resp.CLIVersions, row)
	}
	cliRows.Close()
	if err := cliRows.Err(); err != nil {
		return resp, err
	}

	return resp, nil
}

const adminStatsIssueStatusSQL = `
SELECT status, COUNT(*) AS count
FROM issue
GROUP BY status
ORDER BY count DESC, status ASC`

const adminStatsIssuePrioritySQL = `
SELECT priority, COUNT(*) AS count
FROM issue
GROUP BY priority
ORDER BY count DESC, priority ASC`

const adminStatsIssuesByDaySQL = `
SELECT DATE(created_at) AS day, COUNT(*) AS count
FROM issue
WHERE created_at >= $1
GROUP BY day`

const adminStatsCommentsByDaySQL = `
SELECT DATE(created_at) AS day, COUNT(*) AS count
FROM comment
WHERE created_at >= $1
GROUP BY day`

// The two correlated rollups are joined onto "user" instead of grouping the
// activity rows, so a user who only commented is still represented.
const adminStatsTopCreatorsSQL = `
SELECT u.id::text, u.name, u.email,
       COALESCE(i.count, 0) AS issues,
       COALESCE(c.count, 0) AS comments
FROM "user" u
LEFT JOIN (
    SELECT creator_id, COUNT(*) AS count
    FROM issue
    WHERE creator_type = 'member' AND created_at >= $1
    GROUP BY creator_id
) i ON i.creator_id = u.id
LEFT JOIN (
    SELECT author_id, COUNT(*) AS count
    FROM comment
    WHERE author_type = 'member' AND created_at >= $2
    GROUP BY author_id
) c ON c.author_id = u.id
WHERE COALESCE(i.count, 0) + COALESCE(c.count, 0) > 0
ORDER BY (COALESCE(i.count, 0) + COALESCE(c.count, 0)) DESC, u.name ASC
LIMIT $3`

// Projects are counted through issues opened in the window (the LEFT JOIN's
// predicate), so a project with no recent work drops out instead of listing a
// lifetime total.
const adminStatsProjectsSQL = `
SELECT p.id::text, p.title, w.name,
       COUNT(i.id) AS issues,
       COUNT(i.id) FILTER (WHERE i.status = 'done') AS done,
       COUNT(i.id) FILTER (WHERE i.status NOT IN ('done', 'cancelled')) AS open
FROM project p
JOIN workspace w ON w.id = p.workspace_id
LEFT JOIN issue i ON i.project_id = p.id AND i.created_at >= $1
GROUP BY p.id, p.title, w.name
HAVING COUNT(i.id) > 0
ORDER BY issues DESC, p.title ASC
LIMIT $2`

const adminStatsCLIVersionsSQL = `
SELECT COALESCE(metadata->>'cli_version', '') AS version, COUNT(*) AS count
FROM agent_runtime
GROUP BY version
ORDER BY count DESC, version ASC`
