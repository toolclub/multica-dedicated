// Member credential-destination audit endpoint (Seeyon-only).
//
// Read-only: it answers "which of this workspace's members sent variable names
// to an agent owned by another workspace, and when" from the append-only
// task_variable_use audit. It never returns a value, task content or the
// publisher's task id — only the variable names, the member and the owning
// workspace. by AI.Coding
package sharing

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Credential usage window bounds (spec CU-2 / AC4). Out-of-range values are
// clamped, never rejected: the audit page must always open.
const (
	credentialUsageDefaultDays = 30
	credentialUsageMinDays     = 1
	credentialUsageMaxDays     = 90
)

// credentialUsageSummary is the aggregate over the returned window. It counts
// what the list shows, so it can never disagree with `entries`.
type credentialUsageSummary struct {
	Tasks     int `json:"tasks"`
	Members   int `json:"members"`
	Variables int `json:"variables"`
}

// credentialUsageEntry is one task's audit row: when, who, which agent, where
// the credentials went and which variable NAMES were sent. Values, task
// content, issue/chat titles and the publisher's task id are deliberately
// absent from this type (spec CU-3).
type credentialUsageEntry struct {
	UsedAt                 string   `json:"used_at"`
	UserID                 string   `json:"user_id"`
	UserName               any      `json:"user_name"`
	AgentID                string   `json:"agent_id"`
	AgentName              string   `json:"agent_name"`
	PublisherWorkspaceID   string   `json:"publisher_workspace_id"`
	PublisherWorkspaceName string   `json:"publisher_workspace_name"`
	Variables              []string `json:"variables"`
}

type credentialUsageResponse struct {
	Summary credentialUsageSummary `json:"summary"`
	Entries []credentialUsageEntry `json:"entries"`
}

// credentialUsageDays turns the ?days= query value into a window length.
// Absent or non-numeric input falls back to the documented default; a numeric
// value is clamped into [1, max]. It never fails: AC4 chooses clamping over a
// 400 so a bookmarked `days=365` URL keeps working and simply shows 90 days.
func credentialUsageDays(raw string) int {
	days, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return credentialUsageDefaultDays
	}
	if days < credentialUsageMinDays {
		return credentialUsageMinDays
	}
	if days > credentialUsageMaxDays {
		return credentialUsageMaxDays
	}
	return days
}

// CredentialUsage — GET /api/sharing/credential-usage (spec CU-1..CU-3).
//
// The route is registered on the workspace-member layer, so every caller is a
// member; the role branch below is the only visibility rule. owner/admin pass
// no member filter and see the whole workspace, a plain member is scoped to
// their own user id. Filtering happens in SQL, not in Go: there is no path
// that loads another member's rows and then hides them.
func (a *API) CredentialUsage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workspaceID := middleware.WorkspaceIDFromContext(ctx)
	member, has := middleware.MemberFromContext(ctx)
	if workspaceID == "" || !has {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "workspace_member_required"})
		return
	}

	days := credentialUsageDays(r.URL.Query().Get("days"))
	viewer := pgtype.UUID{}
	if member.Role != "owner" && member.Role != "admin" {
		viewer = member.UserID
	}
	rows, err := a.Q.ListWorkspaceCredentialUsage(ctx, db.ListWorkspaceCredentialUsageParams{
		WorkspaceID:  util.MustParseUUID(workspaceID),
		ViewerUserID: viewer,
		Since: pgtype.Timestamptz{
			Time:  time.Now().Add(-time.Duration(days) * 24 * time.Hour),
			Valid: true,
		},
	})
	if err != nil {
		slog.ErrorContext(ctx, "credential usage: query failed",
			"workspace_id", workspaceID, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": "failed_to_load_credential_usage",
		})
		return
	}

	// Resolve the two display names in two batch reads. Both are best-effort:
	// a missing name must not drop the audit row (it still says who and when).
	userIDs := make([]pgtype.UUID, 0, len(rows))
	wsIDs := make([]pgtype.UUID, 0, len(rows))
	seenWS := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		userIDs = append(userIDs, row.UserID)
		wsID := util.UUIDToString(row.PublisherWorkspaceID)
		if _, dup := seenWS[wsID]; dup {
			continue
		}
		seenWS[wsID] = struct{}{}
		wsIDs = append(wsIDs, row.PublisherWorkspaceID)
	}
	names := a.userNames(ctx, userIDs)
	wsNames := map[string]string{}
	if len(wsIDs) > 0 {
		if wss, err := a.Q.GetWorkspacesByIDs(ctx, wsIDs); err == nil {
			for _, ws := range wss {
				wsNames[util.UUIDToString(ws.ID)] = ws.Name
			}
		} else {
			slog.WarnContext(ctx, "credential usage: load workspace names failed", "error", err)
		}
	}

	entries := make([]credentialUsageEntry, 0, len(rows))
	members := make(map[string]struct{}, len(rows))
	variables := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		userID := util.UUIDToString(row.UserID)
		members[userID] = struct{}{}
		// `names` is already DISTINCT and ordered by SQL; copy it so the JSON
		// array is stable, and start from a non-nil slice so an empty result
		// encodes as [] instead of null.
		used := append([]string{}, row.Names...)
		for _, name := range used {
			variables[name] = struct{}{}
		}
		usedAt := ""
		if row.UsedAt.Valid {
			usedAt = row.UsedAt.Time.UTC().Format(time.RFC3339)
		}
		publisherID := util.UUIDToString(row.PublisherWorkspaceID)
		entries = append(entries, credentialUsageEntry{
			UsedAt:                 usedAt,
			UserID:                 userID,
			UserName:               nameOrNull(names, row.UserID),
			AgentID:                util.UUIDToString(row.AgentID),
			AgentName:              row.AgentName,
			PublisherWorkspaceID:   publisherID,
			PublisherWorkspaceName: wsNames[publisherID],
			Variables:              used,
		})
	}

	writeJSON(w, http.StatusOK, credentialUsageResponse{
		Summary: credentialUsageSummary{
			Tasks:     len(entries),
			Members:   len(members),
			Variables: len(variables),
		},
		Entries: entries,
	})
}
