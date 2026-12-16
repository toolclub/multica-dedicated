package handler

// Super-admin console: instance-wide, read-only views behind
// user.is_super_admin.
//
// This file is a self-contained add-on. It deliberately does NOT touch the
// shared sqlc surface (pkg/db/generated) or the existing handler files: the
// three cross-workspace reads below are plain SQL executed through h.DB, and
// every response type lives here. That keeps future merges with upstream
// Multica limited to the single route block in cmd/server/router.go and this
// file. See the /api/admin group there for the mount point.
//
// Access control: every handler starts with requireSuperAdmin, which reuses
// the already-established middleware.IsSuperAdmin check (user.is_super_admin
// plus the SUPER_ADMIN_EMAILS bootstrap). Non-admins get 403, never a
// workspace-scoped fallback.

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/migrations"
	"github.com/multica-ai/multica/server/internal/realtime"
)

// requireSuperAdmin resolves the caller and rejects anyone who is not an
// instance super admin. It writes the error response itself; callers return
// immediately when ok is false.
func (h *Handler) requireSuperAdmin(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return "", false
	}
	if !h.isSuperAdmin(r.Context(), userID) {
		writeError(w, http.StatusForbidden, "super admin access required")
		return "", false
	}
	return userID, true
}

// adminConsoleDefaultDays is the activity window the console uses when the
// caller does not choose one; 7 keeps the list tabs' original "recent activity"
// meaning.
const adminConsoleDefaultDays = 7

// adminConsoleMaxDays bounds the window so a crafted request cannot ask for a
// scan wider than a year.
const adminConsoleMaxDays = 365

func adminConsoleParseDays(raw string) int {
	days, err := strconv.Atoi(raw)
	if err != nil || days <= 0 {
		return adminConsoleDefaultDays
	}
	if days > adminConsoleMaxDays {
		return adminConsoleMaxDays
	}
	return days
}

// adminConsoleWindow returns the activity cut-off and the scan cut-off. The
// scan always looks at least 30 days back so LastActiveAt stays meaningful even
// when the activity window is short.
func adminConsoleWindow(days int) (since, scanSince time.Time) {
	now := time.Now().UTC()
	since = now.Add(-time.Duration(days) * 24 * time.Hour)
	scanDays := days
	if scanDays < 30 {
		scanDays = 30
	}
	scanSince = now.Add(-time.Duration(scanDays) * 24 * time.Hour)
	return since, scanSince
}

type AdminWorkspaceResponse struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Slug        string  `json:"slug"`
	Description *string `json:"description"`
	AvatarURL   *string `json:"avatar_url"`
	IssuePrefix string  `json:"issue_prefix"`
	MemberCount int64   `json:"member_count"`
	AgentCount  int64   `json:"agent_count"`
	IssueCount  int64   `json:"issue_count"`
	// CLIVersion is the freshest `cli_version` reported by any runtime in the
	// workspace, or null when no runtime has checked in yet.
	CLIVersion *string `json:"cli_version"`
	// OwnerName / OwnerEmail are the current workspace owners (role=owner),
	// earliest member first, joined with ", ". Null when the workspace has no
	// owner row (ownership transfer rewrites these, unlike the old creator
	// column).
	OwnerName  *string `json:"owner_name"`
	OwnerEmail *string `json:"owner_email"`
	// RuntimeOnlineCount is how many runtimes are online right now. Tasks is how
	// many tasks the workspace's agents completed inside the requested window
	// (WindowDays, default 7); LastActiveAt is the most recent completion within
	// a scan bounded to at least 30 days, so it stays meaningful for short
	// windows.
	RuntimeOnlineCount int64   `json:"runtime_online_count"`
	Tasks              int64   `json:"tasks"`
	WindowDays         int     `json:"window_days"`
	LastActiveAt       *string `json:"last_active_at"`
	CreatedAt          string  `json:"created_at"`
	UpdatedAt          string  `json:"updated_at"`
}

// ListAdminWorkspaces returns every workspace on the instance with the rollup
// counts the console table renders. Reserved for super admins — a regular user
// gets their membership set from GET /api/workspaces instead.
func (h *Handler) ListAdminWorkspaces(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}

	days := adminConsoleParseDays(r.URL.Query().Get("days"))
	since, scanSince := adminConsoleWindow(days)

	const query = `WITH task_aggs AS (
    SELECT a.workspace_id,
           COUNT(*) FILTER (WHERE atq.completed_at >= $1) AS tasks,
           MAX(atq.completed_at) AS last_active_at
    FROM agent a
    JOIN agent_task_queue atq ON atq.agent_id = a.id
    WHERE atq.completed_at >= $2
    GROUP BY a.workspace_id
),
run_aggs AS (
    SELECT workspace_id, COUNT(*) AS runtime_online_count
    FROM agent_runtime
    WHERE status = 'online'
    GROUP BY workspace_id
)
SELECT w.id, w.name, w.slug, w.description, w.avatar_url,
       w.created_at, w.updated_at, w.issue_prefix,
       (SELECT COUNT(*) FROM member m WHERE m.workspace_id = w.id) AS member_count,
       (SELECT COUNT(*) FROM agent a WHERE a.workspace_id = w.id AND a.archived_at IS NULL) AS agent_count,
       (SELECT COUNT(*) FROM issue i WHERE i.workspace_id = w.id) AS issue_count,
       (SELECT string_agg(u.name, ', ' ORDER BY m.created_at, m.id)
          FROM member m JOIN "user" u ON u.id = m.user_id
         WHERE m.workspace_id = w.id AND m.role = 'owner') AS owner_name,
       (SELECT string_agg(u.email, ', ' ORDER BY m.created_at, m.id)
          FROM member m JOIN "user" u ON u.id = m.user_id
         WHERE m.workspace_id = w.id AND m.role = 'owner') AS owner_email,
       (SELECT NULLIF(rt.metadata->>'cli_version', '')
          FROM agent_runtime rt
         WHERE rt.workspace_id = w.id
           AND NULLIF(rt.metadata->>'cli_version', '') IS NOT NULL
         ORDER BY rt.last_seen_at DESC NULLS LAST, rt.created_at DESC
         LIMIT 1) AS cli_version,
       COALESCE(ra.runtime_online_count, 0) AS runtime_online_count,
       COALESCE(ta.tasks, 0) AS tasks,
       ta.last_active_at
FROM workspace w
LEFT JOIN run_aggs ra ON ra.workspace_id = w.id
LEFT JOIN task_aggs ta ON ta.workspace_id = w.id
ORDER BY w.created_at ASC`

	rows, err := h.DB.Query(r.Context(), query, since, scanSince)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list workspaces")
		return
	}
	defer rows.Close()

	resp := []AdminWorkspaceResponse{}
	for rows.Next() {
		// lastActiveAt is a timestamptz and must be scanned as time.Time:
		// pgx returns timestamptz as time.Time and refuses to convert it into a
		// *string in binary format, so scanning it as a string makes every
		// request with activity 500.
		var (
			id, name, slug, issuePrefix         string
			description, avatarURL              *string
			ownerName, ownerEmail, cliVersion   *string
			lastActiveAt                        *time.Time
			createdAt, updatedAt                time.Time
			memberCount, agentCount, issueCount int64
			runtimeOnlineCount, tasks           int64
		)
		if err := rows.Scan(
			&id, &name, &slug, &description, &avatarURL,
			&createdAt, &updatedAt, &issuePrefix,
			&memberCount, &agentCount, &issueCount,
			&ownerName, &ownerEmail, &cliVersion,
			&runtimeOnlineCount, &tasks, &lastActiveAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read workspaces")
			return
		}
		item := AdminWorkspaceResponse{
			ID:                 id,
			Name:               name,
			Slug:               slug,
			Description:        description,
			AvatarURL:          avatarURL,
			IssuePrefix:        issuePrefix,
			MemberCount:        memberCount,
			AgentCount:         agentCount,
			IssueCount:         issueCount,
			CLIVersion:         cliVersion,
			OwnerName:          ownerName,
			OwnerEmail:         ownerEmail,
			RuntimeOnlineCount: runtimeOnlineCount,
			Tasks:              tasks,
			WindowDays:         days,
			CreatedAt:          createdAt.UTC().Format(time.RFC3339),
			UpdatedAt:          updatedAt.UTC().Format(time.RFC3339),
		}
		if lastActiveAt != nil {
			s := lastActiveAt.UTC().Format(time.RFC3339)
			item.LastActiveAt = &s
		}
		resp = append(resp, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read workspaces")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

type AdminUserResponse struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Email        string  `json:"email"`
	AvatarURL    *string `json:"avatar_url"`
	IsSuperAdmin bool    `json:"is_super_admin"`
	OnboardedAt  *string `json:"onboarded_at"`
	CreatedAt    string  `json:"created_at"`
}

// ListAdminUsers returns every account on the instance. The user table is
// global (not workspace-scoped), so this needs no join.
func (h *Handler) ListAdminUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}

	const query = `SELECT id, name, email, avatar_url, is_super_admin, onboarded_at, created_at
FROM "user"
ORDER BY created_at ASC`

	rows, err := h.DB.Query(r.Context(), query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list users")
		return
	}
	defer rows.Close()

	resp := []AdminUserResponse{}
	for rows.Next() {
		var (
			id, name, email string
			avatarURL       *string
			isSuperAdmin    bool
			onboardedAt     *time.Time
			createdAt       time.Time
		)
		if err := rows.Scan(&id, &name, &email, &avatarURL, &isSuperAdmin, &onboardedAt, &createdAt); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read users")
			return
		}
		item := AdminUserResponse{
			ID:           id,
			Name:         name,
			Email:        email,
			AvatarURL:    avatarURL,
			IsSuperAdmin: isSuperAdmin,
			CreatedAt:    createdAt.UTC().Format(time.RFC3339),
		}
		if onboardedAt != nil {
			s := onboardedAt.UTC().Format(time.RFC3339)
			item.OnboardedAt = &s
		}
		resp = append(resp, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read users")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

type AdminRuntimeResponse struct {
	ID            string  `json:"id"`
	WorkspaceID   string  `json:"workspace_id"`
	WorkspaceName string  `json:"workspace_name"`
	WorkspaceSlug string  `json:"workspace_slug"`
	DaemonID      *string `json:"daemon_id"`
	Name          string  `json:"name"`
	CustomName    *string `json:"custom_name"`
	RuntimeMode   string  `json:"runtime_mode"`
	Provider      string  `json:"provider"`
	Status        string  `json:"status"`
	Visibility    string  `json:"visibility"`
	LastSeenAt    *string `json:"last_seen_at"`
	CreatedAt     string  `json:"created_at"`
}

// ListAdminRuntimes returns every runtime on the instance with its owning
// workspace, so an operator can see fleet health without entering each
// workspace in turn.
func (h *Handler) ListAdminRuntimes(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}

	const query = `SELECT r.id, r.workspace_id, w.name, w.slug, r.daemon_id, r.name,
       r.custom_name, r.runtime_mode, r.provider, r.status, r.visibility,
       r.last_seen_at, r.created_at
FROM agent_runtime r
JOIN workspace w ON w.id = r.workspace_id
ORDER BY r.created_at DESC`

	rows, err := h.DB.Query(r.Context(), query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list runtimes")
		return
	}
	defer rows.Close()

	resp := []AdminRuntimeResponse{}
	for rows.Next() {
		var (
			id, workspaceID, workspaceName, workspaceSlug   string
			daemonID, customName                            *string
			name, runtimeMode, provider, status, visibility string
			lastSeenAt                                      *time.Time
			createdAt                                       time.Time
		)
		if err := rows.Scan(
			&id, &workspaceID, &workspaceName, &workspaceSlug, &daemonID, &name,
			&customName, &runtimeMode, &provider, &status, &visibility,
			&lastSeenAt, &createdAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read runtimes")
			return
		}
		item := AdminRuntimeResponse{
			ID:            id,
			WorkspaceID:   workspaceID,
			WorkspaceName: workspaceName,
			WorkspaceSlug: workspaceSlug,
			DaemonID:      daemonID,
			Name:          name,
			CustomName:    customName,
			RuntimeMode:   runtimeMode,
			Provider:      provider,
			Status:        status,
			Visibility:    visibility,
			CreatedAt:     createdAt.UTC().Format(time.RFC3339),
		}
		if lastSeenAt != nil {
			s := lastSeenAt.UTC().Format(time.RFC3339)
			item.LastSeenAt = &s
		}
		resp = append(resp, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read runtimes")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

type AdminAgentResponse struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	WorkspaceID   string  `json:"workspace_id"`
	WorkspaceName string  `json:"workspace_name"`
	WorkspaceSlug string  `json:"workspace_slug"`
	RuntimeMode   string  `json:"runtime_mode"`
	Provider      *string `json:"provider"`
	// Status is the agent's own lifecycle state (idle/working/blocked/error/
	// offline); RuntimeStatus is the reachability of the runtime it is bound
	// to (online/offline), which is what "active" means to an operator.
	Status        string  `json:"status"`
	RuntimeStatus *string `json:"runtime_status"`
	LastSeenAt    *string `json:"last_seen_at"`
	// OwnerID / OwnerName / OwnerEmail identify the member the agent belongs to
	// (agent.owner_id), so an operator can see the attribution the workspace
	// list already shows. All three are null for global/system agents with no
	// owner row.
	OwnerID    *string `json:"owner_id"`
	OwnerName  *string `json:"owner_name"`
	OwnerEmail *string `json:"owner_email"`
	// RunningCount / QueuedCount are the agent's current workload; Tasks /
	// LastActiveAt are its completed-task activity over the requested window
	// (WindowDays, default 7).
	RunningCount int64   `json:"running_count"`
	QueuedCount  int64   `json:"queued_count"`
	Tasks        int64   `json:"tasks"`
	WindowDays   int     `json:"window_days"`
	LastActiveAt *string `json:"last_active_at"`
	ArchivedAt   *string `json:"archived_at"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
}

// ListAdminAgents returns every agent on the instance with the workspace it
// belongs to, its runtime reachability, its current workload, and its recent
// task activity. Archived agents are included so an operator can still see
// retired capacity; the console renders them as archived. Reserved for super
// admins — the workspace-scoped agent list stays at GET /api/workspaces/{id}.
func (h *Handler) ListAdminAgents(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}

	days := adminConsoleParseDays(r.URL.Query().Get("days"))
	since, scanSince := adminConsoleWindow(days)

	const query = `WITH task_aggs AS (
    SELECT atq.agent_id,
           COUNT(*) FILTER (WHERE atq.completed_at >= $1) AS tasks,
           MAX(atq.completed_at) AS last_active_at
    FROM agent_task_queue atq
    WHERE atq.completed_at >= $2
    GROUP BY atq.agent_id
),
load_aggs AS (
    SELECT atq.agent_id,
           COUNT(*) FILTER (WHERE atq.status = 'running') AS running_count,
           COUNT(*) FILTER (WHERE atq.status IN ('queued', 'dispatched', 'waiting_local_directory')) AS queued_count
    FROM agent_task_queue atq
    WHERE atq.status IN ('running', 'queued', 'dispatched', 'waiting_local_directory')
    GROUP BY atq.agent_id
)
SELECT a.id, a.name, a.workspace_id, w.name, w.slug,
       a.runtime_mode, a.status, a.created_at, a.updated_at, a.archived_at,
       rt.provider, rt.status, rt.last_seen_at,
       o.name, o.email, a.owner_id,
       COALESCE(la.running_count, 0) AS running_count,
       COALESCE(la.queued_count, 0) AS queued_count,
       COALESCE(ta.tasks, 0) AS tasks,
       ta.last_active_at
FROM agent a
JOIN workspace w ON w.id = a.workspace_id
LEFT JOIN agent_runtime rt ON rt.id = a.runtime_id
LEFT JOIN "user" o ON o.id = a.owner_id
LEFT JOIN task_aggs ta ON ta.agent_id = a.id
LEFT JOIN load_aggs la ON la.agent_id = a.id
ORDER BY ta.last_active_at DESC NULLS LAST, a.created_at DESC`

	rows, err := h.DB.Query(r.Context(), query, since, scanSince)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agents")
		return
	}
	defer rows.Close()

	resp := []AdminAgentResponse{}
	for rows.Next() {
		var (
			id, name, workspaceID, workspaceName, workspaceSlug string
			runtimeMode, status                                 string
			createdAt, updatedAt                                time.Time
			archivedAt, lastSeenAt, lastActiveAt                *time.Time
			provider, runtimeStatus, ownerID                    *string
			ownerName, ownerEmail                               *string
			runningCount, queuedCount, tasks                    int64
		)
		if err := rows.Scan(
			&id, &name, &workspaceID, &workspaceName, &workspaceSlug,
			&runtimeMode, &status, &createdAt, &updatedAt, &archivedAt,
			&provider, &runtimeStatus, &lastSeenAt,
			&ownerName, &ownerEmail, &ownerID,
			&runningCount, &queuedCount, &tasks, &lastActiveAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read agents")
			return
		}
		item := AdminAgentResponse{
			ID:            id,
			Name:          name,
			WorkspaceID:   workspaceID,
			WorkspaceName: workspaceName,
			WorkspaceSlug: workspaceSlug,
			RuntimeMode:   runtimeMode,
			Provider:      provider,
			Status:        status,
			RuntimeStatus: runtimeStatus,
			OwnerID:       ownerID,
			OwnerName:     ownerName,
			OwnerEmail:    ownerEmail,
			RunningCount:  runningCount,
			QueuedCount:   queuedCount,
			Tasks:         tasks,
			WindowDays:    days,
			CreatedAt:     createdAt.UTC().Format(time.RFC3339),
			UpdatedAt:     updatedAt.UTC().Format(time.RFC3339),
		}
		if archivedAt != nil {
			s := archivedAt.UTC().Format(time.RFC3339)
			item.ArchivedAt = &s
		}
		if lastSeenAt != nil {
			s := lastSeenAt.UTC().Format(time.RFC3339)
			item.LastSeenAt = &s
		}
		if lastActiveAt != nil {
			s := lastActiveAt.UTC().Format(time.RFC3339)
			item.LastActiveAt = &s
		}
		resp = append(resp, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read agents")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

type AdminHealthReadiness struct {
	Status     string `json:"status"`
	Database   string `json:"database"`
	Migrations string `json:"migrations"`
	Applied    int64  `json:"applied_migrations"`
	Required   int    `json:"required_migrations"`
}

type AdminHealthResponse struct {
	ServerVersion string               `json:"server_version"`
	PID           int                  `json:"pid"`
	ServerTime    string               `json:"server_time"`
	Readiness     AdminHealthReadiness `json:"readiness"`
	Realtime      map[string]any       `json:"realtime"`
	DaemonWS      map[string]any       `json:"daemon_ws"`
}

// GetAdminHealth summarizes the running instance: build version, process id,
// schema readiness (applied vs required migrations), and the in-process
// realtime / daemon-WebSocket counters. It is the super-admin-gated counterpart
// of /health + /health/realtime, so the console can show one page without
// depending on whether REALTIME_METRICS_TOKEN or loopback-only access is set.
func (h *Handler) GetAdminHealth(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}

	readiness := AdminHealthReadiness{Status: "ok", Database: "ok", Migrations: "ok"}

	required, err := migrations.AllVersions()
	readiness.Required = len(required)
	if err != nil || len(required) == 0 {
		readiness.Status = "not_ready"
		readiness.Migrations = "error"
	} else {
		var applied int64
		if err := h.DB.QueryRow(r.Context(),
			`SELECT COUNT(*) FROM schema_migrations WHERE version = ANY($1)`,
			required,
		).Scan(&applied); err != nil {
			readiness.Status = "not_ready"
			readiness.Database = "error"
			readiness.Migrations = "unknown"
		} else {
			readiness.Applied = applied
			if applied < int64(len(required)) {
				readiness.Status = "not_ready"
				readiness.Migrations = "out_of_date"
			}
		}
	}

	writeJSON(w, http.StatusOK, AdminHealthResponse{
		ServerVersion: h.cfg.ServerVersion,
		PID:           os.Getpid(),
		ServerTime:    time.Now().UTC().Format(time.RFC3339),
		Readiness:     readiness,
		Realtime:      realtime.M.Snapshot(),
		DaemonWS:      daemonws.M.Snapshot(),
	})
}

type updateAdminUserSuperAdminRequest struct {
	IsSuperAdmin bool `json:"is_super_admin"`
}

type adminUserSuperAdminResponse struct {
	ID           string `json:"id"`
	IsSuperAdmin bool   `json:"is_super_admin"`
}

// SetAdminUserSuperAdmin grants or revokes the instance super-admin flag.
//
// This is the self-service path the flag previously lacked (operators had to
// edit the database or set SUPER_ADMIN_EMAILS). Two guards keep it from
// bricking an instance:
//
//   - revoking is rejected when it would leave zero super admins, so the
//     console can never lock everyone out;
//   - only the flag is written. Granting it is exactly the same reach the
//     caller already has, so there is no privilege the actor could not have
//     exercised directly.
//
// Demoting oneself is allowed (the last-admin guard still applies); the client
// re-reads /api/me afterwards and leaves the console.
func (h *Handler) SetAdminUserSuperAdmin(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireSuperAdmin(w, r); !ok {
		return
	}

	targetID := chi.URLParam(r, "id")
	targetUUID, ok := parseUUIDOrBadRequest(w, targetID, "user id")
	if !ok {
		return
	}

	var req updateAdminUserSuperAdminRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if !req.IsSuperAdmin {
		var remaining int64
		if err := h.DB.QueryRow(r.Context(),
			`SELECT COUNT(*) FROM "user" WHERE is_super_admin = true AND id <> $1`,
			targetUUID,
		).Scan(&remaining); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read super admins")
			return
		}
		if remaining == 0 {
			writeError(w, http.StatusConflict, "cannot remove the last super admin")
			return
		}
	}

	var flag bool
	if err := h.DB.QueryRow(r.Context(),
		`UPDATE "user" SET is_super_admin = $2, updated_at = now()
		 WHERE id = $1
		 RETURNING is_super_admin`,
		targetUUID, req.IsSuperAdmin,
	).Scan(&flag); err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}

	writeJSON(w, http.StatusOK, adminUserSuperAdminResponse{
		ID:           uuidToString(targetUUID),
		IsSuperAdmin: flag,
	})
}
