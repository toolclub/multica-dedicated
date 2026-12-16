package handler

import (
	"net/http"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ---------------------------------------------------------------------------
// Flow ("需求流速") dashboard
//
// One read endpoint splits each terminal task into the three stages of its
// lifecycle so the dashboard can answer "how fast does work flow, and which
// stage eats the time":
//
//   GET /api/dashboard/flow/daily        per-date queue/wait/run stages + counts
//
// A second endpoint covers the human half of the wait — time issues sat in a
// tracked status waiting for a person:
//
//   GET /api/dashboard/flow/human-wait   window totals for in_review / blocked
//
// Accepts ?days=N (defaults to 30, capped at 365), ?tz=<IANA> to slice the day
// buckets in the viewer's calendar, and an optional ?project_id=<uuid>.
//
// The series is date-bucketed, so it uses parseSinceParamInTZ (N+1 calendar
// days, surplus day trimmed client-side) exactly like runtime/daily and
// failures/daily — see the dashboard header in dashboard.go. It carries no
// agent dimension, so workspace membership is the only access requirement.
// ---------------------------------------------------------------------------

// DashboardFlowDailyResponse is one (date) bucket of task-stage durations and
// terminal-task counts. `CompletedCount` is the throughput numerator and
// `TaskCount` the denominator for the per-task averages.
type DashboardFlowDailyResponse struct {
	Date string `json:"date"`
	// Throughput: tasks that reached `completed` on this date.
	CompletedCount int32 `json:"completed_count"`
	FailedCount    int32 `json:"failed_count"`
	CancelledCount int32 `json:"cancelled_count"`
	// Every terminal task with all three timestamps (the average denominator).
	TaskCount int32 `json:"task_count"`
	// created_at -> dispatched_at: waiting to be picked up.
	QueueSeconds int64 `json:"queue_seconds"`
	// dispatched_at -> started_at: picked up, not yet running (includes
	// waiting_local_directory).
	WaitSeconds int64 `json:"wait_seconds"`
	// started_at -> completed_at: actually executing.
	RunSeconds int64 `json:"run_seconds"`
}

// GetDashboardFlowDaily returns per-date task-stage durations and counts for
// the workspace, optionally scoped to a project. Bucketed by completed_at and
// sliced in the viewer's tz so the Flow tab lines up with the other tabs.
func (h *Handler) GetDashboardFlowDaily(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.workspaceMember(w, r, workspaceID); !ok {
		return
	}
	projectID, ok := parseProjectIDParam(w, r)
	if !ok {
		return
	}
	tz := h.resolveViewingTZ(r)
	since := parseSinceParamInTZ(r, 30, tz)

	rows, err := h.Queries.ListDashboardFlowDaily(r.Context(), db.ListDashboardFlowDailyParams{
		WorkspaceID: parseUUID(workspaceID),
		Tz:          tz,
		Since:       since,
		ProjectID:   projectID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list flow daily")
		return
	}

	resp := make([]DashboardFlowDailyResponse, len(rows))
	for i, row := range rows {
		resp[i] = DashboardFlowDailyResponse{
			Date:           row.Date.Time.Format("2006-01-02"),
			CompletedCount: row.CompletedCount,
			FailedCount:    row.FailedCount,
			CancelledCount: row.CancelledCount,
			TaskCount:      row.TaskCount,
			QueueSeconds:   row.QueueSeconds,
			WaitSeconds:    row.WaitSeconds,
			RunSeconds:     row.RunSeconds,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// DashboardHumanWaitResponse is the window-level "waiting for the human" half
// of the flow metric: how long issues that left a tracked status in the window
// had accumulated there. `review` is `in_review` (delivered, awaiting human
// confirmation); `blocked` is the `blocked` status (external dependency). The
// client divides seconds by the matching count for the per-issue average.
//
// Sourced from the zero-growth accumulator columns on `issue` (migration 564):
// no per-episode history, so a multi-round wait is attributed to the issue's
// most recent leave.
type DashboardHumanWaitResponse struct {
	ReviewSeconds     int64 `json:"review_seconds"`
	ReviewIssueCount  int32 `json:"review_issue_count"`
	BlockedSeconds    int64 `json:"blocked_seconds"`
	BlockedIssueCount int32 `json:"blocked_issue_count"`
}

// GetDashboardHumanWait returns the workspace (optionally project-scoped)
// human-wait totals for the trailing window. Windowed by the exact N-day
// cutoff on `*_ended_at`; there is no date bucket, so nothing is trimmed
// client-side.
func (h *Handler) GetDashboardHumanWait(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.workspaceMember(w, r, workspaceID); !ok {
		return
	}
	projectID, ok := parseProjectIDParam(w, r)
	if !ok {
		return
	}
	tz := h.resolveViewingTZ(r)
	since := parseExactSinceParamInTZ(r, 30, tz)

	row, err := h.Queries.GetDashboardHumanWait(r.Context(), db.GetDashboardHumanWaitParams{
		WorkspaceID: parseUUID(workspaceID),
		Since:       since,
		ProjectID:   projectID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get human wait")
		return
	}

	writeJSON(w, http.StatusOK, DashboardHumanWaitResponse{
		ReviewSeconds:     row.ReviewSeconds,
		ReviewIssueCount:  row.ReviewIssueCount,
		BlockedSeconds:    row.BlockedSeconds,
		BlockedIssueCount: row.BlockedIssueCount,
	})
}
