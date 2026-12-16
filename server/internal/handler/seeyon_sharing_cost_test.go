// Regression tests for resource/cost attribution (sub-requirement ③).
//
// Data reality these tests encode (and the earlier design premise got wrong):
// `task_usage_hourly.workspace_id` is the AGENT's workspace, i.e. the
// publisher (rollup stamps `agent.workspace_id`, migration 102). The usage side
// — who invoked the run — only exists on `agent_task_queue`'s issue/chat
// context. So:
//
//   - the publisher's workspace usage view carries all of its agents' runs and
//     reports the ones invoked from other workspaces as the shared segment
//     (usage only, no amount — the publisher already pays for them);
//   - the receiver's workspace usage view carries none of the shared runs, but
//     keeps its own runs untouched;
//   - cost follows the runtime (`agent_runtime.workspace_id`); a run with no
//     runtime row has unknown attribution (design A6) and is reported by the
//     separate unattributed endpoint instead of being charged to anyone.
//
// Fixtures therefore use the production shape: queue + task_usage rows driven
// through the real hourly rollup, with issues/chat sessions distinguishing the
// usage side. Covers spec COST-1/COST-2/COST-3/COST-5/COST-6/COST-8/COST-9/
// COST-10 and AC1/AC2/AC3/AC5/AC8.
package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// costUsageDailyJSON mirrors DashboardUsageDailyResponse plus the shared-usage
// segment. Decoding into a local struct (rather than the response type) keeps
// the assertion honest about the wire contract.
type costUsageDailyJSON struct {
	Date              string `json:"date"`
	Provider          string `json:"provider"`
	Model             string `json:"model"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	CacheReadTokens   int64  `json:"cache_read_tokens"`
	CacheWriteTokens  int64  `json:"cache_write_tokens"`
	CostUSDTicks      int64  `json:"cost_usd_ticks"`
	UncostedInput     int64  `json:"uncosted_input_tokens"`
	TaskCount         int64  `json:"task_count"`
	SharedTaskCount   int64  `json:"shared_task_count"`
	SharedInputTokens int64  `json:"shared_input_tokens"`
	SharedOutput      int64  `json:"shared_output_tokens"`
	SharedCacheRead   int64  `json:"shared_cache_read_tokens"`
	SharedCacheWrite  int64  `json:"shared_cache_write_tokens"`
}

// costUsageByAgentJSON mirrors DashboardUsageByAgentResponse plus the shared
// segment.
type costUsageByAgentJSON struct {
	AgentID           string `json:"agent_id"`
	Model             string `json:"model"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	CostUSDTicks      int64  `json:"cost_usd_ticks"`
	TaskCount         int64  `json:"task_count"`
	SharedTaskCount   int64  `json:"shared_task_count"`
	SharedInputTokens int64  `json:"shared_input_tokens"`
	SharedOutput      int64  `json:"shared_output_tokens"`
	SharedCacheRead   int64  `json:"shared_cache_read_tokens"`
	SharedCacheWrite  int64  `json:"shared_cache_write_tokens"`
}

// seedCostIssue creates an issue in workspaceID; its workspace is the run's
// usage side for the attribution join.
func seedCostIssue(t *testing.T, workspaceID string) string {
	t.Helper()
	return seedCostIssueInProject(t, workspaceID, "")
}

// seedCostIssueInProject is seedCostIssue with an optional project, so a run's
// rollup bucket carries that project id (the ?project_id filter slices on it).
func seedCostIssueInProject(t *testing.T, workspaceID, projectID string) string {
	t.Helper()
	cols := testutil.Cols{"workspace_id": workspaceID}
	if projectID != "" {
		cols["project_id"] = projectID
	}
	return dbfx.Issue(t, "cost attribution context", cols)
}

// seedCostChat creates a chat session in workspaceID for agentID; a chat
// session is the other way a run carries a usage-side workspace.
func seedCostChat(t *testing.T, workspaceID, agentID string) string {
	t.Helper()
	var chatID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, status)
		VALUES ($1, $2, $3, 'cost attribution context', 'active')
		RETURNING id
	`, workspaceID, agentID, testUserID).Scan(&chatID); err != nil {
		t.Fatalf("insert chat session: %v", err)
	}
	return chatID
}

// seedCostRun inserts one real-shaped run: a completed queue row for agentID
// (whose workspace is the publisher) whose context is an issue in issueWS or a
// chat session in chatWS, plus its task_usage row. Empty issueWS/chatWS means
// the run has no context at all (COST-8).
//
// The test drives the real hourly rollup afterwards (rollUpHourlyUsage), so the
// dashboard reads exactly the shape production writes. An empty runtimeID
// leaves the queue's `runtime_id` NULL — the historical "runtime was unbound"
// shape (migration 251) and the canonical unknown-attribution fixture.
func seedCostRun(
	t *testing.T,
	agentID, runtimeID, issueWS, chatWS, model string,
	in, out, cacheRead, cacheWrite, costTicks int64,
) {
	t.Helper()
	seedCostRunInProject(t, agentID, runtimeID, issueWS, chatWS, "", model,
		in, out, cacheRead, cacheWrite, costTicks)
}

// seedCostRunInProject is seedCostRun with the issue's project id, used by the
// project-scoped shared-segment test.
func seedCostRunInProject(
	t *testing.T,
	agentID, runtimeID, issueWS, chatWS, projectID, model string,
	in, out, cacheRead, cacheWrite, costTicks int64,
) {
	t.Helper()
	cols := testutil.Cols{
		"status":       "completed",
		"started_at":   testutil.Raw("now() - interval '5 minutes'"),
		"completed_at": testutil.Raw("now()"),
		"created_at":   testutil.Raw("now()"),
	}
	if runtimeID != "" {
		cols["runtime_id"] = runtimeID
	}
	switch {
	case issueWS != "":
		cols["issue_id"] = seedCostIssueInProject(t, issueWS, projectID)
	case chatWS != "":
		cols["chat_session_id"] = seedCostChat(t, chatWS, agentID)
	}
	taskID := dbfx.Task(t, agentID, cols)
	dbfx.Exec(t, `
		INSERT INTO task_usage (
			task_id, provider, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_usd_ticks, created_at
		) VALUES ($1, 'cost-test', $2, $3, $4, $5, $6, $7, now())
	`, taskID, model, in, out, cacheRead, cacheWrite, costTicks)
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`DELETE FROM task_usage_hourly WHERE model = $1`, model)
	})
}

// seedHourlyUsageWithRuntime inserts one hourly bucket with an explicit
// runtime id. The hourly table has no FK to `agent_runtime`, so the id may be
// dangling — the shape a bucket keeps after its runtime row is gone.
func seedHourlyUsageWithRuntime(
	t *testing.T,
	workspaceID, agentID, runtimeID, model string,
	in, out, taskCount, costTicks int64,
) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO task_usage_hourly (
			bucket_hour, workspace_id, runtime_id, agent_id, project_id,
			provider, model, input_tokens, output_tokens, cache_read_tokens,
			cache_write_tokens, task_count, event_count, cost_usd_ticks
		) VALUES (
			date_trunc('hour', now()), $1, $2, $3, NULL,
			'cost-test', $4, $5, $6, 0, 0, $7, $7, $8
		)
	`, workspaceID, runtimeID, agentID, model, in, out, taskCount, costTicks); err != nil {
		t.Fatalf("insert task_usage_hourly: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`DELETE FROM task_usage_hourly WHERE model = $1`, model)
	})
}

// seedOrphanHourlyUsage inserts one stale hourly bucket whose runtime row no
// longer exists (a fresh dangling id).
func seedOrphanHourlyUsage(t *testing.T, workspaceID, agentID, model string, in, out, taskCount, costTicks int64) {
	t.Helper()
	seedHourlyUsageWithRuntime(t, workspaceID, agentID, uuid.NewString(), model, in, out, taskCount, costTicks)
}

// seedDanglingRuntimeRun inserts a completed run whose queue `runtime_id`
// points at a runtime row that does not exist, plus its task_usage row and the
// matching hourly bucket. The FK would reject such a queue row, so the insert
// disables FK triggers for its own transaction (`session_replication_role`);
// this reproduces the historical "runtime row deleted, row still points at it"
// shape without deleting the queue row. The shared segment must keep this run
// (runtime_id is non-null) while the cost filter drops it (no runtime row).
func seedDanglingRuntimeRun(
	t *testing.T,
	agentID, publisherWS, issueWS, model string,
	in, out, cacheRead, cacheWrite, costTicks int64,
) {
	t.Helper()
	ctx := context.Background()
	missingRuntime := uuid.NewString()
	issueID := seedCostIssue(t, issueWS)

	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin dangling-runtime fixture: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		t.Fatalf("disable FK triggers for fixture: %v", err)
	}
	var taskID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, workspace_id, issue_id, runtime_id, status,
			started_at, completed_at, created_at
		) VALUES ($1, $2, $3, $4, 'completed',
			now() - interval '5 minutes', now(), now())
		RETURNING id
	`, agentID, issueWS, issueID, missingRuntime).Scan(&taskID); err != nil {
		t.Fatalf("insert queue row with dangling runtime: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO task_usage (
			task_id, provider, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_usd_ticks, created_at
		) VALUES ($1, 'cost-test', $2, $3, $4, $5, $6, $7, now())
	`, taskID, model, in, out, cacheRead, cacheWrite, costTicks); err != nil {
		t.Fatalf("insert usage for dangling runtime: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit dangling-runtime fixture: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`DELETE FROM agent_task_queue WHERE id = $1`, taskID)
	})
	seedHourlyUsageWithRuntime(t, publisherWS, agentID, missingRuntime, model, in, out, 1, costTicks)
}

// rollUpHourlyUsage drives the production rollup so freshly inserted
// task_usage rows reach task_usage_hourly before assertions (the cron tick
// would otherwise handle it 5 minutes later). Same call the dashboard tests
// use.
func rollUpHourlyUsage(t *testing.T) {
	t.Helper()
	dbfx.Exec(t, `
		SELECT rollup_task_usage_hourly_window('1970-01-01'::timestamptz, now() + interval '1 hour')
	`)
}

// usageRequest authenticates as userID inside workspaceID against a dashboard
// endpoint. newRequest defaults to the shared handler fixture's workspace, so
// the workspace header has to be overridden.
func usageRequest(userID, workspaceID, path string) *http.Request {
	req := newRequestAs(userID, http.MethodGet, path, nil)
	req.Header.Set("X-Workspace-ID", workspaceID)
	return req
}

func getUsageDaily(t *testing.T, userID, workspaceID string) []costUsageDailyJSON {
	t.Helper()
	return getUsageDailyQuery(t, userID, workspaceID, "/api/dashboard/usage/daily?days=30&tz=UTC")
}

func getUsageDailyQuery(t *testing.T, userID, workspaceID, path string) []costUsageDailyJSON {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.GetDashboardUsageDaily(w, usageRequest(userID, workspaceID, path))
	if w.Code != http.StatusOK {
		t.Fatalf("usage/daily: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var rows []costUsageDailyJSON
	if err := json.NewDecoder(w.Body).Decode(&rows); err != nil {
		t.Fatalf("decode usage/daily: %v", err)
	}
	return rows
}

// costUsageUnattributedJSON mirrors DashboardUsageUnattributedResponse. No
// amount field exists on the wire — unknown attribution has no price.
type costUsageUnattributedJSON struct {
	TaskCount        int64 `json:"task_count"`
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

func getUsageUnattributed(t *testing.T, userID, workspaceID string) costUsageUnattributedJSON {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.GetDashboardUsageUnattributed(w, usageRequest(userID, workspaceID,
		"/api/dashboard/usage/unattributed?days=30&tz=UTC"))
	if w.Code != http.StatusOK {
		t.Fatalf("usage/unattributed: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var row costUsageUnattributedJSON
	if err := json.NewDecoder(w.Body).Decode(&row); err != nil {
		t.Fatalf("decode usage/unattributed: %v", err)
	}
	return row
}

func getUsageByAgent(t *testing.T, userID, workspaceID string) []costUsageByAgentJSON {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.GetDashboardUsageByAgent(w, usageRequest(userID, workspaceID,
		"/api/dashboard/usage/by-agent?days=30&tz=UTC"))
	if w.Code != http.StatusOK {
		t.Fatalf("usage/by-agent: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var rows []costUsageByAgentJSON
	if err := json.NewDecoder(w.Body).Decode(&rows); err != nil {
		t.Fatalf("decode usage/by-agent: %v", err)
	}
	return rows
}

func findDailyRow(t *testing.T, rows []costUsageDailyJSON, model string) costUsageDailyJSON {
	t.Helper()
	for _, row := range rows {
		if row.Model == model {
			return row
		}
	}
	t.Fatalf("no usage/daily row for model %q (rows: %+v)", model, rows)
	return costUsageDailyJSON{}
}

func findByAgentRow(t *testing.T, rows []costUsageByAgentJSON, agentID, model string) costUsageByAgentJSON {
	t.Helper()
	for _, row := range rows {
		if row.AgentID == agentID && row.Model == model {
			return row
		}
	}
	t.Fatalf("no usage/by-agent row for agent %s model %q (rows: %+v)", agentID, model, rows)
	return costUsageByAgentJSON{}
}

// TestWorkspaceUsageCostAttribution covers the publisher-side split and the
// edges in one fixture: a publisher's agent is invoked from a receiver's
// issue, from the publisher's own issue, with no context at all, and once with
// a runtime that no longer exists.
func TestWorkspaceUsageCostAttribution(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	pubWS, pubOwner := seedWorkspace(t, "cost-attr-pub")
	recvWS, recvOwner := seedWorkspace(t, "cost-attr-recv")

	runtimeID := dbfx.Runtime(t, "cost-attr-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-attr-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})

	// One model for the rolled-up runs so the hourly rollup merges them into a
	// single bucket and the shared segment has to be a strict subset of the
	// totals.
	const (
		model  = "cost-attr-model"
		orphan = "cost-attr-orphan-model"
	)

	// Invoked from the receiver's issue: usage is the receiver's, money is the
	// publisher's.
	seedCostRun(t, agentID, runtimeID, recvWS, "", model, 1_000, 200, 10, 5, 1_000_000_000)
	// Invoked from the publisher's own issue: not shared.
	seedCostRun(t, agentID, runtimeID, pubWS, "", model, 500, 100, 0, 0, 2_000_000_000)
	// No context at all: belongs to no usage side, so not shared (COST-8).
	seedCostRun(t, agentID, runtimeID, "", "", model, 300, 50, 0, 0, 3_000_000_000)
	// A historical run whose runtime ROW was deleted while its queue row still
	// points at the missing id: usage stays, cost has no owner. The shared
	// segment keeps it because the queue runtime_id is non-null (rollup
	// population), while the cost FILTER drops it.
	seedDanglingRuntimeRun(t, agentID, pubWS, recvWS, orphan, 100, 10, 0, 0, 9_000_000_000)

	rollUpHourlyUsage(t)

	// Publisher's view: the three live runs are usage and cost; one of them
	// came from the receiver's context and must be the shared segment.
	rows := getUsageDaily(t, pubOwner, pubWS)
	row := findDailyRow(t, rows, model)
	if row.InputTokens != 1_800 || row.OutputTokens != 350 ||
		row.CacheReadTokens != 10 || row.CacheWriteTokens != 5 || row.TaskCount != 3 {
		t.Fatalf("publisher usage totals wrong: %+v", row)
	}
	if row.CostUSDTicks != 6_000_000_000 {
		t.Fatalf("publisher cost should sum runs on its runtime (6e9), got %d", row.CostUSDTicks)
	}
	if row.SharedTaskCount != 1 || row.SharedInputTokens != 1_000 ||
		row.SharedOutput != 200 || row.SharedCacheRead != 10 || row.SharedCacheWrite != 5 {
		t.Fatalf("shared segment should carry only the receiver-context run: %+v", row)
	}

	// The orphaned runtime bucket keeps its usage and contributes no cost, but
	// its known usage side is another workspace: with `queue.runtime_id` NULL
	// the run must still count in shared_* (a missing runtime affects the
	// amount, never the shared usage).
	orphanRow := findDailyRow(t, rows, orphan)
	if orphanRow.InputTokens != 100 || orphanRow.OutputTokens != 10 || orphanRow.TaskCount != 1 {
		t.Fatalf("orphan usage should still count: %+v", orphanRow)
	}
	if orphanRow.CostUSDTicks != 0 || orphanRow.UncostedInput != 0 {
		t.Fatalf("unknown runtime attribution must not cost anyone: %+v", orphanRow)
	}
	if orphanRow.SharedTaskCount != 1 || orphanRow.SharedInputTokens != 100 ||
		orphanRow.SharedOutput != 10 {
		t.Fatalf("unknown runtime with a receiver context must stay in shared usage: %+v", orphanRow)
	}

	// The unattributed endpoint reports that run's usage separately (COST-9):
	// one run, tokens intact, no amount on the wire.
	unattributed := getUsageUnattributed(t, pubOwner, pubWS)
	if unattributed.TaskCount != 1 ||
		unattributed.InputTokens != 100 || unattributed.OutputTokens != 10 {
		t.Fatalf("unattributed usage should report the unknown-runtime run: %+v", unattributed)
	}
	// No amount key at all: unknown attribution has nobody to charge.
	raw := httptest.NewRecorder()
	testHandler.GetDashboardUsageUnattributed(raw, usageRequest(pubOwner, pubWS,
		"/api/dashboard/usage/unattributed?days=30&tz=UTC"))
	if strings.Contains(raw.Body.String(), "cost") {
		t.Fatalf("unattributed response must not carry a cost field: %s", raw.Body.String())
	}
	// Workspace membership gates it. A user who is not a member gets the
	// workspace-hiding 404 (same guard as every dashboard endpoint), not a 403
	// that would reveal the workspace exists.
	foreign := httptest.NewRecorder()
	testHandler.GetDashboardUsageUnattributed(foreign, usageRequest(recvOwner, pubWS,
		"/api/dashboard/usage/unattributed?days=30&tz=UTC"))
	if foreign.Code != http.StatusNotFound {
		t.Fatalf("non-member should get 404 on unattributed usage, got %d: %s",
			foreign.Code, foreign.Body.String())
	}

	// Per-agent view agrees with the daily one.
	byAgent := getUsageByAgent(t, pubOwner, pubWS)
	agentRow := findByAgentRow(t, byAgent, agentID, model)
	if agentRow.CostUSDTicks != 6_000_000_000 ||
		agentRow.SharedTaskCount != 1 || agentRow.SharedInputTokens != 1_000 {
		t.Fatalf("by-agent split wrong: %+v", agentRow)
	}

	// Receiver's view: none of the publisher's runs (COST-2). No cost, and no
	// shared segment either — the receiver never sees someone else's spend.
	if rows := getUsageDaily(t, recvOwner, recvWS); len(rows) != 0 {
		t.Fatalf("receiver usage view must not contain shared runs, got %+v", rows)
	}
	if rows := getUsageByAgent(t, recvOwner, recvWS); len(rows) != 0 {
		t.Fatalf("receiver by-agent view must not contain shared runs, got %+v", rows)
	}
}

// TestWorkspaceUsageNoSharingUnchanged pins the no-sharing numbers with exact
// values: with nothing invoked from another workspace, cost / tokens / runs
// read exactly as before and the shared segment stays empty (COST-5).
func TestWorkspaceUsageNoSharingUnchanged(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	ws, owner := seedWorkspace(t, "cost-no-sharing")
	runtimeID := dbfx.Runtime(t, "cost-no-sharing-runtime", testutil.Cols{"workspace_id": ws})
	agentID := dbfx.Agent(t, "cost-no-sharing-agent", runtimeID, testutil.Cols{
		"workspace_id": ws,
		"owner_id":     owner,
	})

	const (
		modelA = "cost-no-sharing-model-a"
		modelB = "cost-no-sharing-model-b"
	)
	seedCostRun(t, agentID, runtimeID, ws, "", modelA, 1_000, 200, 10, 5, 1_000_000_000)
	seedCostRun(t, agentID, runtimeID, ws, "", modelB, 500, 50, 0, 0, 2_000_000_000)
	rollUpHourlyUsage(t)

	rows := getUsageDaily(t, owner, ws)
	if len(rows) != 2 {
		t.Fatalf("expected exactly the two fixture rows, got %+v", rows)
	}
	rowA := findDailyRow(t, rows, modelA)
	if rowA.InputTokens != 1_000 || rowA.OutputTokens != 200 ||
		rowA.CacheReadTokens != 10 || rowA.CacheWriteTokens != 5 ||
		rowA.TaskCount != 1 || rowA.CostUSDTicks != 1_000_000_000 {
		t.Fatalf("no-sharing row A changed: %+v", rowA)
	}
	if rowA.SharedTaskCount != 0 || rowA.SharedInputTokens != 0 ||
		rowA.SharedOutput != 0 || rowA.SharedCacheRead != 0 || rowA.SharedCacheWrite != 0 {
		t.Fatalf("no-sharing workspace must have an empty shared segment: %+v", rowA)
	}
	rowB := findDailyRow(t, rows, modelB)
	if rowB.InputTokens != 500 || rowB.OutputTokens != 50 ||
		rowB.TaskCount != 1 || rowB.CostUSDTicks != 2_000_000_000 {
		t.Fatalf("no-sharing row B changed: %+v", rowB)
	}

	var cost, input, output, tasks int64
	for _, r := range rows {
		cost += r.CostUSDTicks
		input += r.InputTokens
		output += r.OutputTokens
		tasks += r.TaskCount
	}
	if cost != 3_000_000_000 || input != 1_500 || output != 250 || tasks != 2 {
		t.Fatalf("no-sharing totals changed: cost=%d input=%d output=%d tasks=%d",
			cost, input, output, tasks)
	}

	byAgent := getUsageByAgent(t, owner, ws)
	agentRow := findByAgentRow(t, byAgent, agentID, modelA)
	if agentRow.CostUSDTicks != 1_000_000_000 || agentRow.SharedTaskCount != 0 ||
		agentRow.SharedInputTokens != 0 {
		t.Fatalf("no-sharing by-agent row changed: %+v", agentRow)
	}

	// Every run here has a runtime, so nothing is unattributed (COST-9).
	if got := getUsageUnattributed(t, owner, ws); got != (costUsageUnattributedJSON{}) {
		t.Fatalf("no-sharing workspace should report no unattributed usage: %+v", got)
	}
}

// shareUsageCostJSON is the publisher summary row as this change extends it.
// The cost fields are pointers because the server omits them for callers who
// only see the block as the agent owner (spec COST-4 / design A4). Status may
// be "active", "rejected" or "revoked" (COST-10).
type shareUsageCostJSON struct {
	WorkspaceID        string `json:"workspace_id"`
	WorkspaceName      string `json:"workspace_name"`
	Status             string `json:"status"`
	Calls              int    `json:"calls"`
	InputTokens        int64  `json:"input_tokens"`
	OutputTokens       int64  `json:"output_tokens"`
	CacheReadTokens    int64  `json:"cache_read_tokens"`
	CacheWriteTokens   int64  `json:"cache_write_tokens"`
	CostUSDTicks       *int64 `json:"cost_usd_ticks"`
	UncostedInput      *int64 `json:"uncosted_input_tokens"`
	UncostedOutput     *int64 `json:"uncosted_output_tokens"`
	UncostedCacheRead  *int64 `json:"uncosted_cache_read_tokens"`
	UncostedCacheWrite *int64 `json:"uncosted_cache_write_tokens"`
}

func shareUsageEntries(t *testing.T, api *sharing.API, wsID, userID, agentID string) (*httptest.ResponseRecorder, []shareUsageCostJSON) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/agents/x/share-usage", nil)
	req = withURLParam(req, "agentId", agentID)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), wsID, loadMemberRow(t, wsID, userID)))
	rec := httptest.NewRecorder()
	api.ShareUsage(rec, req)
	if rec.Code != http.StatusOK {
		return rec, nil
	}
	var body struct {
		Entries []shareUsageCostJSON `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode share-usage: %v", err)
	}
	return rec, body.Entries
}

// TestShareUsageCostByTargetWorkspace checks the publisher-side split: tokens
// and cost per target workspace (issue and chat contexts alike), the
// publisher's own runs excluded, no-context runs reported nowhere, unknown
// runtime attribution contributing no cost, the amount still hidden from
// anyone who is not the publisher's owner/admin, and the target row surviving
// a revoked share with status "revoked" (COST-10).
func TestShareUsageCostByTargetWorkspace(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	pubWS, pubOwner := seedWorkspace(t, "cost-share-pub")
	recvWS, _ := seedWorkspace(t, "cost-share-recv")

	runtimeID := dbfx.Runtime(t, "cost-share-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-share-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, agentID, recvWS, testUserID); err != nil {
		t.Fatalf("seed share: %v", err)
	}

	const (
		modelIssue   = "cost-share-model-issue"
		modelChat    = "cost-share-model-chat"
		modelSelf    = "cost-share-model-self"
		modelNone    = "cost-share-model-none"
		modelUnknown = "cost-share-model-unknown-runtime"
	)
	// Two models behind the receiver's usage so the summary has to sum, one of
	// them through a chat session to cover that context path.
	seedCostRun(t, agentID, runtimeID, recvWS, "", modelIssue, 1_000, 100, 0, 0, 5_000_000_000)
	seedCostRun(t, agentID, runtimeID, "", recvWS, modelChat, 500, 50, 0, 0, 1_000_000_000)
	// The publisher using its own agent must NOT show up in any target row.
	seedCostRun(t, agentID, runtimeID, pubWS, "", modelSelf, 9_999, 9_999, 0, 0, 7_000_000_000)
	// No context: belongs to no target workspace.
	seedCostRun(t, agentID, runtimeID, "", "", modelNone, 777, 77, 0, 0, 7_000_000_000)
	// Receiver context with no runtime row (unbound history, migration 251):
	// tokens count, money does not (there is no cost owner to charge).
	seedCostRun(t, agentID, "", recvWS, "", modelUnknown, 100, 10, 0, 0, 9_000_000_000)

	api := &sharing.API{Q: testHandler.Queries}

	// Publisher owner: tokens + cost, per target workspace, self-use excluded.
	rec, entries := shareUsageEntries(t, api, pubWS, pubOwner, agentID)
	if rec.Code != http.StatusOK {
		t.Fatalf("publisher owner should read share usage, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1: %s", len(entries), rec.Body.String())
	}
	entry := entries[0]
	if entry.WorkspaceID != recvWS {
		t.Fatalf("wrong target workspace: %+v", entry)
	}
	if entry.InputTokens != 1_600 || entry.OutputTokens != 160 {
		t.Fatalf("target tokens should sum every receiver-context run and exclude self-use: %+v", entry)
	}
	if entry.CostUSDTicks == nil || *entry.CostUSDTicks != 6_000_000_000 {
		t.Fatalf("target cost should be 6e9 ticks (5e9 + 1e9; no self-use, no unknown runtime), got %+v", entry.CostUSDTicks)
	}
	if entry.UncostedInput == nil || entry.UncostedOutput == nil {
		t.Fatalf("cost split fields should be present for owner/admin: %+v", entry)
	}

	// Revoking the share deletes the row but must not erase history: the target
	// stays, labelled "revoked", with the same usage and amount (COST-10). The
	// name is the existing workspace's name, never a snapshot.
	if _, err := testPool.Exec(context.Background(), `
		DELETE FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2
	`, agentID, recvWS); err != nil {
		t.Fatalf("revoke share: %v", err)
	}
	rec, entries = shareUsageEntries(t, api, pubWS, pubOwner, agentID)
	if rec.Code != http.StatusOK {
		t.Fatalf("publisher owner should still read share usage after revoke, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 {
		t.Fatalf("revoked target should stay visible: entries = %d (%s)", len(entries), rec.Body.String())
	}
	revoked := entries[0]
	if revoked.WorkspaceID != recvWS || revoked.Status != "revoked" {
		t.Fatalf("revoked target row wrong: %+v", revoked)
	}
	if revoked.WorkspaceName == "" {
		t.Fatalf("existing workspace name should be resolved for a revoked target: %+v", revoked)
	}
	if revoked.InputTokens != 1_600 || revoked.Calls != 3 {
		t.Fatalf("history must survive revocation: %+v", revoked)
	}
	if revoked.CostUSDTicks == nil || *revoked.CostUSDTicks != 6_000_000_000 {
		t.Fatalf("revoked target should keep its amount for owner/admin: %+v", revoked.CostUSDTicks)
	}

	// A plain member of the publishing workspace sees nothing at all (rule ①).
	if rec, _ := shareUsageEntries(t, api, pubWS, testUserID, agentID); rec.Code != http.StatusForbidden {
		t.Fatalf("plain publisher member should get 403, got %d: %s", rec.Code, rec.Body.String())
	}

	// The agent owner sees the usage but not the money (spec COST-4 / A4).
	// The account gets a unique email so a crashed run cannot poison the next
	// one with a duplicate-key insert, and the agent's owner_id is restored
	// before cleanup so removing the throwaway user does not hit the FK.
	plainOwnerID := addWorkspaceMember(t, pubWS,
		"cost-share-agent-owner-"+uuid.NewString()+"@multica.test", "member")
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent SET owner_id = $1 WHERE id = $2`, plainOwnerID, agentID); err != nil {
		t.Fatalf("reassign agent owner: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`UPDATE agent SET owner_id = $1 WHERE id = $2`, pubOwner, agentID)
	})
	rec, entries = shareUsageEntries(t, api, pubWS, plainOwnerID, agentID)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent owner should read share usage, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 {
		t.Fatalf("agent owner entries = %d, want 1", len(entries))
	}
	ownerEntry := entries[0]
	if ownerEntry.InputTokens != 1_600 {
		t.Fatalf("agent owner should still see tokens, got %+v", ownerEntry)
	}
	if ownerEntry.CostUSDTicks != nil || ownerEntry.UncostedInput != nil {
		t.Fatalf("amount must be filtered server-side for a plain-membership owner: %+v", ownerEntry)
	}
}

// TestWorkspaceUsageReceiverKeepsOwnRuns is the mixed-view regression: the
// receiver's own run and a shared run sit in the same context workspace, and
// the receiver's view must keep exactly its own row. The earlier negative test
// only asserted "zero rows", which would have passed even if the attribution
// join accidentally dropped the receiver's own usage.
func TestWorkspaceUsageReceiverKeepsOwnRuns(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	pubWS, pubOwner := seedWorkspace(t, "cost-recv-own-pub")
	recvWS, recvOwner := seedWorkspace(t, "cost-recv-own-recv")

	pubRuntimeID := dbfx.Runtime(t, "cost-recv-own-pub-runtime", testutil.Cols{"workspace_id": pubWS})
	pubAgentID := dbfx.Agent(t, "cost-recv-own-pub-agent", pubRuntimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	recvRuntimeID := dbfx.Runtime(t, "cost-recv-own-runtime", testutil.Cols{"workspace_id": recvWS})
	recvAgentID := dbfx.Agent(t, "cost-recv-own-agent", recvRuntimeID, testutil.Cols{
		"workspace_id": recvWS,
		"owner_id":     recvOwner,
	})

	const (
		modelShared = "cost-recv-own-shared-model"
		modelOwn    = "cost-recv-own-model"
	)
	// The publisher's agent, invoked from the receiver's issue: only the
	// publisher's view may show it.
	seedCostRun(t, pubAgentID, pubRuntimeID, recvWS, "", modelShared, 1_000, 100, 0, 0, 1_000_000_000)
	// The receiver's own agent in its own issue: must survive untouched.
	seedCostRun(t, recvAgentID, recvRuntimeID, recvWS, "", modelOwn, 200, 20, 5, 0, 500_000_000)
	rollUpHourlyUsage(t)

	rows := getUsageDaily(t, recvOwner, recvWS)
	if len(rows) != 1 {
		t.Fatalf("receiver view should hold only its own run, got %+v", rows)
	}
	own := findDailyRow(t, rows, modelOwn)
	if own.InputTokens != 200 || own.OutputTokens != 20 || own.CacheReadTokens != 5 ||
		own.CostUSDTicks != 500_000_000 || own.SharedTaskCount != 0 ||
		own.SharedInputTokens != 0 {
		t.Fatalf("receiver's own run changed: %+v", own)
	}

	byAgent := getUsageByAgent(t, recvOwner, recvWS)
	if len(byAgent) != 1 || byAgent[0].AgentID != recvAgentID || byAgent[0].Model != modelOwn {
		t.Fatalf("receiver by-agent view should hold only its own agent: %+v", byAgent)
	}

	// The publisher sees the shared run and none of the receiver's own.
	pubRows := getUsageDaily(t, pubOwner, pubWS)
	if len(pubRows) != 1 {
		t.Fatalf("publisher view should hold only its own agent's run, got %+v", pubRows)
	}
	shared := findDailyRow(t, pubRows, modelShared)
	if shared.SharedTaskCount != 1 || shared.SharedInputTokens != 1_000 ||
		shared.CostUSDTicks != 1_000_000_000 {
		t.Fatalf("publisher shared row wrong: %+v", shared)
	}
}

// TestWorkspaceUsageRestrictedSharedSegmentFolded covers the interaction
// between per-agent visibility and the shared segment: a plain member receives
// the restricted bucket, and that bucket must still carry the shared usage of
// the agents it hides, or "restricted bucket + visible agents" stops adding up
// to the workspace total.
func TestWorkspaceUsageRestrictedSharedSegmentFolded(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	ws, owner := seedWorkspace(t, "cost-restricted-fold")
	recvWS, _ := seedWorkspace(t, "cost-restricted-fold-recv")

	runtimeID := dbfx.Runtime(t, "cost-restricted-fold-runtime", testutil.Cols{"workspace_id": ws})
	agentID := dbfx.Agent(t, "cost-restricted-fold-agent", runtimeID, testutil.Cols{
		"workspace_id":    ws,
		"owner_id":        owner,
		"visibility":      "private",
		"permission_mode": "private",
	})
	const model = "cost-restricted-fold-model"
	seedCostRun(t, agentID, runtimeID, recvWS, "", model, 700, 70, 3, 2, 2_000_000_000)
	rollUpHourlyUsage(t)

	// testUserID is a plain member of ws, so the private agent folds away.
	rows := getUsageByAgent(t, testUserID, ws)
	if len(rows) != 1 {
		t.Fatalf("plain member should see exactly the folded bucket, got %+v", rows)
	}
	row := findByAgentRow(t, rows, restrictedAgentsRowID, model)
	if row.SharedTaskCount != 1 || row.SharedInputTokens != 700 ||
		row.SharedOutput != 70 || row.SharedCacheRead != 3 || row.SharedCacheWrite != 2 {
		t.Fatalf("folded bucket should carry the restricted agent's shared segment: %+v", row)
	}
	for _, r := range rows {
		if r.AgentID == agentID {
			t.Fatalf("private agent id must not leak to a plain member: %+v", r)
		}
	}
}

// TestWorkspaceUsageSharedSegmentByProject pins that the shared segment obeys
// the ?project_id filter exactly like the hourly totals it annotates: only runs
// whose issue belongs to the project are counted.
func TestWorkspaceUsageSharedSegmentByProject(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	pubWS, pubOwner := seedWorkspace(t, "cost-shared-project-pub")
	recvWS, _ := seedWorkspace(t, "cost-shared-project-recv")
	runtimeID := dbfx.Runtime(t, "cost-shared-project-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-shared-project-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	projectID := dbfx.Project(t, "cost shared project", testutil.Cols{"workspace_id": recvWS})

	const (
		modelInProject = "cost-shared-project-model-in"
		modelNoProject = "cost-shared-project-model-out"
	)
	seedCostRunInProject(t, agentID, runtimeID, recvWS, "", projectID, modelInProject,
		400, 40, 0, 0, 1_000_000_000)
	seedCostRun(t, agentID, runtimeID, recvWS, "", modelNoProject, 900, 90, 0, 0, 2_000_000_000)
	rollUpHourlyUsage(t)

	filtered := getUsageDailyQuery(t, pubOwner, pubWS,
		"/api/dashboard/usage/daily?days=30&tz=UTC&project_id="+projectID)
	if len(filtered) != 1 {
		t.Fatalf("project filter should keep only the project's hourly group, got %+v", filtered)
	}
	inProject := findDailyRow(t, filtered, modelInProject)
	if inProject.SharedTaskCount != 1 || inProject.SharedInputTokens != 400 {
		t.Fatalf("project-scoped shared segment wrong: %+v", inProject)
	}
	if filtered[0].Model == modelNoProject {
		t.Fatalf("no-project run leaked into a project-filtered view: %+v", filtered)
	}

	// Without the filter both groups carry their own shared run.
	all := getUsageDaily(t, pubOwner, pubWS)
	if row := findDailyRow(t, all, modelNoProject); row.SharedTaskCount != 1 {
		t.Fatalf("unfiltered shared segment should include the no-project run: %+v", row)
	}
}

// TestWorkspaceUsageSharedSegmentWaitsForRollup pins the lag semantics: shared
// usage is a subset annotation of the hourly totals, so a run that has not been
// rolled up yet must not appear as a shared-only group (the earlier comment
// claimed the opposite). The row appears only after the rollup catches up.
func TestWorkspaceUsageSharedSegmentWaitsForRollup(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	pubWS, pubOwner := seedWorkspace(t, "cost-shared-lag-pub")
	recvWS, _ := seedWorkspace(t, "cost-shared-lag-recv")
	runtimeID := dbfx.Runtime(t, "cost-shared-lag-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-shared-lag-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	const (
		modelLive = "cost-shared-lag-live-model"
		modelLag  = "cost-shared-lag-model"
	)
	// Group A is in the hourly totals: its shared segment is a valid subset.
	seedCostRun(t, agentID, runtimeID, recvWS, "", modelLive, 300, 30, 0, 0, 1_000_000_000)
	rollUpHourlyUsage(t)
	// Group B is seeded AFTER the rollup, so only `task_usage` exists for it.
	// The shared query returns this group; attach must drop it because the
	// hourly totals it annotates do not exist yet.
	seedCostRun(t, agentID, runtimeID, recvWS, "", modelLag, 500, 50, 0, 0, 2_000_000_000)

	rows := getUsageDaily(t, pubOwner, pubWS)
	live := findDailyRow(t, rows, modelLive)
	if live.SharedTaskCount != 1 || live.SharedInputTokens != 300 || live.TaskCount != 1 {
		t.Fatalf("rolled-up group should carry its shared segment: %+v", live)
	}
	for _, row := range rows {
		if row.Model == modelLag {
			t.Fatalf("a not-yet-rolled-up run must not surface as a shared-only group: %+v", row)
		}
	}
	for _, row := range getUsageByAgent(t, pubOwner, pubWS) {
		if row.Model == modelLag {
			t.Fatalf("a not-yet-rolled-up run must not surface by agent either: %+v", row)
		}
	}
}

// TestWorkspaceUsageSharedCountIsPerModelApproximation documents and pins the
// known approximation of `shared_task_count`: it is COUNT(DISTINCT task_id)
// per (date, provider, model), so one run that reported two models is counted
// twice when the client sums groups. The UI says "about N runs" for this
// reason (spec Delta); this test makes the approximation explicit rather than
// silently asserting a false exactness.
func TestWorkspaceUsageSharedCountIsPerModelApproximation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	pubWS, pubOwner := seedWorkspace(t, "cost-shared-count-pub")
	recvWS, _ := seedWorkspace(t, "cost-shared-count-recv")
	runtimeID := dbfx.Runtime(t, "cost-shared-count-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-shared-count-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})

	issueID := seedCostIssue(t, recvWS)
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":   runtimeID,
		"issue_id":     issueID,
		"status":       "completed",
		"started_at":   testutil.Raw("now() - interval '5 minutes'"),
		"completed_at": testutil.Raw("now()"),
		"created_at":   testutil.Raw("now()"),
	})
	const (
		modelA = "cost-shared-count-model-a"
		modelB = "cost-shared-count-model-b"
	)
	// Two usage rows for the SAME run (a provider switch mid-run), so the
	// hourly rollup writes one group per model.
	dbfx.Exec(t, `
		INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens, created_at)
		VALUES ($1, 'cost-test', $2, 100, 10, now()), ($1, 'cost-test', $3, 200, 20, now())
	`, taskID, modelA, modelB)
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`DELETE FROM task_usage_hourly WHERE model = ANY($1)`, []string{modelA, modelB})
	})
	rollUpHourlyUsage(t)

	rows := getUsageDaily(t, pubOwner, pubWS)
	rowA := findDailyRow(t, rows, modelA)
	rowB := findDailyRow(t, rows, modelB)
	if rowA.SharedTaskCount != 1 || rowB.SharedTaskCount != 1 {
		t.Fatalf("each model group counts the same task once: %+v / %+v", rowA, rowB)
	}
	if rowA.SharedTaskCount+rowB.SharedTaskCount != 2 {
		t.Fatalf("known approximation: one run, two model groups -> summed count 2, got %d",
			rowA.SharedTaskCount+rowB.SharedTaskCount)
	}

	byAgent := getUsageByAgent(t, pubOwner, pubWS)
	agentA := findByAgentRow(t, byAgent, agentID, modelA)
	agentB := findByAgentRow(t, byAgent, agentID, modelB)
	if agentA.SharedTaskCount != 1 || agentB.SharedTaskCount != 1 {
		t.Fatalf("by-agent rows carry the same per-model approximation: %+v / %+v", agentA, agentB)
	}
}

// TestShareUsageGlobalAgentHasNoRevokedRows pins the spec boundary for
// `is_global` agents: they reach every workspace without a share row, so a
// cross-workspace run is normal use, not a revocation. The summary lists live
// shares only and never invents revoked targets for them.
func TestShareUsageGlobalAgentHasNoRevokedRows(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	pubWS, pubOwner := seedWorkspace(t, "cost-share-global-pub")
	recvWS, _ := seedWorkspace(t, "cost-share-global-recv")
	liveWS, _ := seedWorkspace(t, "cost-share-global-live")

	runtimeID := dbfx.Runtime(t, "cost-share-global-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-share-global-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
		"is_global":    true,
	})
	// One live share, and one target that only has runs (the revoked
	// candidate a non-global agent would surface).
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, agentID, liveWS, testUserID); err != nil {
		t.Fatalf("seed share: %v", err)
	}
	seedCostRun(t, agentID, runtimeID, recvWS, "", "cost-share-global-model", 100, 10, 0, 0, 1_000_000_000)

	api := &sharing.API{Q: testHandler.Queries}
	rec, entries := shareUsageEntries(t, api, pubWS, pubOwner, agentID)
	if rec.Code != http.StatusOK {
		t.Fatalf("publisher owner should read share usage, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 {
		t.Fatalf("global agent should list only its live share, got %+v", entries)
	}
	if entries[0].WorkspaceID != liveWS || entries[0].Status != "active" {
		t.Fatalf("global agent summary wrong: %+v", entries[0])
	}
}

// TestWorkspaceUsageNullRuntimeNotShared pins the other half of the runtime
// population rule (spec Delta / R2): a run whose queue `runtime_id` was unbound
// (NULL) is unknown attribution, so it must NOT appear in shared_* even though
// its context is another workspace. Its hourly bucket still exists (and keeps
// its usage), and the unattributed endpoint reports it.
func TestWorkspaceUsageNullRuntimeNotShared(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	pubWS, pubOwner := seedWorkspace(t, "cost-null-runtime-pub")
	recvWS, _ := seedWorkspace(t, "cost-null-runtime-recv")
	runtimeID := dbfx.Runtime(t, "cost-null-runtime-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-null-runtime-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	const model = "cost-null-runtime-model"
	// The run was unbound (runtime_id NULL) but its hourly bucket survived.
	seedCostRun(t, agentID, "", recvWS, "", model, 400, 40, 0, 0, 1_000_000_000)
	seedOrphanHourlyUsage(t, pubWS, agentID, model, 400, 40, 1, 1_000_000_000)
	rollUpHourlyUsage(t)

	row := findDailyRow(t, getUsageDaily(t, pubOwner, pubWS), model)
	if row.InputTokens != 400 || row.OutputTokens != 40 || row.TaskCount != 1 {
		t.Fatalf("hourly usage should still surface: %+v", row)
	}
	if row.CostUSDTicks != 0 {
		t.Fatalf("a NULL-runtime run must not carry cost: %+v", row)
	}
	if row.SharedTaskCount != 0 || row.SharedInputTokens != 0 || row.SharedOutput != 0 {
		t.Fatalf("a NULL-runtime run must not be counted in shared_*: %+v", row)
	}

	unattributed := getUsageUnattributed(t, pubOwner, pubWS)
	if unattributed.TaskCount != 1 ||
		unattributed.InputTokens != 400 || unattributed.OutputTokens != 40 {
		t.Fatalf("the NULL-runtime run belongs in the unattributed notice: %+v", unattributed)
	}
}

// A target workspace that only ever produced FAILED runs still appears in the
// publisher summary after its share is revoked (spec AD-3 / AC6): the revoked
// population is the union of `task_usage` targets and the agent_task_queue
// targets, while tokens/cost keep coming only from usage. Before the union the
// row vanished because there was no usage row to derive it from, even though
// `calls` was already queue-derived.
func TestShareUsageRevokedTargetWithOnlyFailedRun(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	pubWS, pubOwner := seedWorkspace(t, "cost-failed-pub")
	recvWS, _ := seedWorkspace(t, "cost-failed-recv")
	runtimeID := dbfx.Runtime(t, "cost-failed-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-failed-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	share := dbfx.Insert(t, "agent_workspace_share", testutil.Cols{
		"agent_id": agentID, "workspace_id": recvWS, "created_by": testUserID, "status": "active",
	})
	issueID := dbfx.Issue(t, "failed run only", testutil.Cols{"workspace_id": recvWS})
	// The run failed before producing any task_usage row: no tokens, no cost.
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
		"status":     "failed",
	})

	api := &sharing.API{Q: testHandler.Queries}
	rec, entries := shareUsageEntries(t, api, pubWS, pubOwner, agentID)
	if rec.Code != http.StatusOK {
		t.Fatalf("share usage: %d %s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 || entries[0].WorkspaceID != recvWS || entries[0].Status != "active" {
		t.Fatalf("live share row wrong: %+v", entries)
	}
	if entries[0].Calls != 1 {
		t.Fatalf("calls must come from the queue even without a usage row: %+v", entries[0])
	}

	if _, err := testPool.Exec(ctx, `DELETE FROM agent_workspace_share WHERE id = $1`, share); err != nil {
		t.Fatalf("revoke share: %v", err)
	}
	rec, entries = shareUsageEntries(t, api, pubWS, pubOwner, agentID)
	if rec.Code != http.StatusOK {
		t.Fatalf("share usage after revoke: %d %s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 {
		t.Fatalf("a target with only failed runs must survive revocation: entries = %d (%s)",
			len(entries), rec.Body.String())
	}
	revoked := entries[0]
	if revoked.WorkspaceID != recvWS || revoked.Status != "revoked" {
		t.Fatalf("revoked row wrong: %+v", revoked)
	}
	if revoked.Calls != 1 {
		t.Fatalf("revoked calls must come from the queue: %+v", revoked)
	}
	if revoked.InputTokens != 0 || revoked.OutputTokens != 0 {
		t.Fatalf("tokens must still come only from usage: %+v", revoked)
	}
	// No usage row means no amount to attribute; the key may be absent (the
	// zero-value segment) but it must never invent a non-zero charge.
	if revoked.CostUSDTicks != nil && *revoked.CostUSDTicks != 0 {
		t.Fatalf("no usage means zero cost for the publisher: %+v", *revoked.CostUSDTicks)
	}
}

// seedCostAutopilotRun inserts one run_only autopilot run and its task: the
// production shape is a task with NO issue and NO chat session but a non-null
// `autopilot_run_id` (CreateAutopilotTask). autopilotWS == "" leaves the run
// without any autopilot context; issueWS != "" additionally binds an issue so
// the precedence (issue before autopilot) can be observed.
//
// The autopilot row lives in the workspace whose context the run belongs to;
// that is the third attribution key (spec AR-2), reachable only through
// agent_task_queue.autopilot_run_id → autopilot_run.autopilot_id → autopilot.
func seedCostAutopilotRun(
	t *testing.T,
	agentID, runtimeID, autopilotWS, issueWS, model string,
	in, out, costTicks int64,
) string {
	t.Helper()
	cols := testutil.Cols{
		"status":       "completed",
		"started_at":   testutil.Raw("now() - interval '5 minutes'"),
		"completed_at": testutil.Raw("now()"),
		"created_at":   testutil.Raw("now()"),
	}
	if runtimeID != "" {
		cols["runtime_id"] = runtimeID
	}
	if autopilotWS != "" {
		var autopilotID, runID string
		if err := testPool.QueryRow(context.Background(), `
			INSERT INTO autopilot (workspace_id, title, assignee_id, created_by_type, created_by_id)
			VALUES ($1, 'cost attribution autopilot', $2, 'member', $3)
			RETURNING id
		`, autopilotWS, agentID, testUserID).Scan(&autopilotID); err != nil {
			t.Fatalf("insert autopilot: %v", err)
		}
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM autopilot WHERE id = $1`, autopilotID)
		})
		if err := testPool.QueryRow(context.Background(), `
			INSERT INTO autopilot_run (autopilot_id, source, status)
			VALUES ($1, 'manual', 'running')
			RETURNING id
		`, autopilotID).Scan(&runID); err != nil {
			t.Fatalf("insert autopilot run: %v", err)
		}
		cols["autopilot_run_id"] = runID
	}
	if issueWS != "" {
		cols["issue_id"] = seedCostIssue(t, issueWS)
	}
	taskID := dbfx.Task(t, agentID, cols)
	dbfx.Exec(t, `
		INSERT INTO task_usage (
			task_id, provider, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_usd_ticks, created_at
		) VALUES ($1, 'cost-test', $2, $3, $4, 0, 0, $5, now())
	`, taskID, model, in, out, costTicks)
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`DELETE FROM task_usage_hourly WHERE model = $1`, model)
	})
	return taskID
}

// TestShareUsageAutopilotAttribution is AC2/AC3 of spec AR-2. A receiver's
// run_only autopilot has neither issue nor chat context, so before the third
// attribution key the money it spent never appeared in the publisher's
// summary. The run is attributed by its autopilot's workspace — after issue and
// chat, before NULL — in the summary cost rows, the `calls` aggregate and the
// publisher's dashboard shared segment. The publisher's own autopilot stays
// self-use; a run with no context at all stays unattributable.
func TestShareUsageAutopilotAttribution(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	pubWS, pubOwner := seedWorkspace(t, "cost-autopilot-pub")
	recvWS, _ := seedWorkspace(t, "cost-autopilot-recv")
	runtimeID := dbfx.Runtime(t, "cost-autopilot-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-autopilot-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_workspace_share (agent_id, workspace_id, created_by, status)
		VALUES ($1, $2, $3, 'active')
	`, agentID, recvWS, testUserID); err != nil {
		t.Fatalf("seed share: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2`, agentID, recvWS)
	})

	const (
		modelRecv = "cost-autopilot-recv"
		modelSelf = "cost-autopilot-self"
		modelBoth = "cost-autopilot-issue-and-run"
		modelNone = "cost-autopilot-none"
	)
	// Receiver's autopilot: no issue, no chat — the shape CreateAutopilotTask
	// writes. This is the run the old attribution dropped on the floor.
	seedCostAutopilotRun(t, agentID, runtimeID, recvWS, "", modelRecv, 800, 80, 3_000_000_000)
	// Publisher's own autopilot: self-use, never a target row.
	seedCostAutopilotRun(t, agentID, runtimeID, pubWS, "", modelSelf, 500, 50, 2_000_000_000)
	// Issue context AND autopilot context: attributed once, by the issue.
	seedCostAutopilotRun(t, agentID, runtimeID, recvWS, recvWS, modelBoth, 400, 40, 1_000_000_000)
	// No issue, no chat, no autopilot: still unattributable (COST-8 / AC3).
	seedCostRun(t, agentID, runtimeID, "", "", modelNone, 700, 70, 0, 0, 7_000_000_000)

	rollUpHourlyUsage(t)

	// Publisher summary: exactly one target row — the receiver — with the
	// autopilot-only run plus the issue+autopilot run, and no self-use.
	api := &sharing.API{Q: testHandler.Queries}
	rec, entries := shareUsageEntries(t, api, pubWS, pubOwner, agentID)
	if rec.Code != http.StatusOK {
		t.Fatalf("publisher owner should read share usage, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1 (no-context and self-use runs must not create rows): %s", len(entries), rec.Body.String())
	}
	entry := entries[0]
	if entry.WorkspaceID != recvWS {
		t.Fatalf("wrong target workspace: %+v", entry)
	}
	if entry.InputTokens != 1_200 || entry.OutputTokens != 120 {
		t.Fatalf("receiver autopilot tokens must be attributed: %+v", entry)
	}
	if entry.CostUSDTicks == nil || *entry.CostUSDTicks != 4_000_000_000 {
		t.Fatalf("receiver autopilot cost must be attributed: %+v", entry.CostUSDTicks)
	}
	// `calls` shares the same attribution rule: both receiver runs, not the
	// publisher's own autopilot and not the no-context run.
	if entry.Calls != 2 {
		t.Fatalf("receiver calls = %d, want 2 (autopilot + issue+autopilot)", entry.Calls)
	}

	// Publisher's dashboard shared segment annotates the same population.
	daily := getUsageDaily(t, pubOwner, pubWS)
	recvRow := findDailyRow(t, daily, modelRecv)
	if recvRow.SharedTaskCount != 1 || recvRow.SharedInputTokens != 800 || recvRow.SharedOutput != 80 {
		t.Fatalf("receiver autopilot must be in the publisher's shared segment: %+v", recvRow)
	}
	selfRow := findDailyRow(t, daily, modelSelf)
	if selfRow.SharedTaskCount != 0 || selfRow.SharedInputTokens != 0 {
		t.Fatalf("publisher's own autopilot must stay self-use: %+v", selfRow)
	}
	// No-context runs contribute to the publisher's totals but never to the
	// shared segment, and they create no target row above.
	noneRow := findDailyRow(t, daily, modelNone)
	if noneRow.SharedTaskCount != 0 || noneRow.SharedInputTokens != 0 {
		t.Fatalf("no-context run must stay unattributable: %+v", noneRow)
	}
}

// TestAgentTasksContextAutopilot is the run-history half of AC2: the receiver
// sees the autopilot run it caused, because the context workspace is derived
// from agent_task_queue.autopilot_run_id → autopilot_run → autopilot.workspace_id.
// The publisher's own autopilot run stays out of the receiver's page.
func TestAgentTasksContextAutopilot(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	pubWS, pubOwner := seedWorkspace(t, "history-autopilot-pub")
	recvWS, _ := seedWorkspace(t, "history-autopilot-recv")
	runtimeID := dbfx.Runtime(t, "history-autopilot-runtime", testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	agentID := dbfx.Agent(t, "history autopilot agent", runtimeID, testutil.Cols{
		"workspace_id":    pubWS,
		"owner_id":        pubOwner,
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	dbfx.InsertNoID(t, "agent_workspace_share", testutil.Cols{
		"agent_id": agentID, "workspace_id": recvWS, "created_by": testUserID, "status": "active",
	}, "agent_id = $1 AND workspace_id = $2", agentID, recvWS)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_workspace_share WHERE agent_id = $1 AND workspace_id = $2`, agentID, recvWS)
	})

	// Receiver autopilot run: no issue/chat, only the autopilot context.
	recvTask := seedCostAutopilotTaskNoUsage(t, agentID, runtimeID, recvWS)
	// Publisher autopilot run: self-use, no issue/chat either.
	pubTask := seedCostAutopilotTaskNoUsage(t, agentID, runtimeID, pubWS)
	// A run with no context at all is in neither caller's page.
	orphanTask := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID})

	list := func(workspaceID, userID string) []AgentTaskResponse {
		t.Helper()
		req := newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks", nil)
		req = withURLParam(req, "id", agentID)
		req = withWorkspaceMemberContextFor(t, req, workspaceID, userID)
		rec := httptest.NewRecorder()
		testHandler.ListAgentTasks(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("list tasks as %s: %d %s", workspaceID, rec.Code, rec.Body.String())
		}
		var tasks []AgentTaskResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &tasks); err != nil {
			t.Fatalf("decode tasks: %v", err)
		}
		return tasks
	}

	ids := func(tasks []AgentTaskResponse) map[string]bool {
		out := make(map[string]bool, len(tasks))
		for _, task := range tasks {
			out[task.ID] = true
		}
		return out
	}

	recvIDs := ids(list(recvWS, testUserID))
	if !recvIDs[recvTask] {
		t.Fatalf("receiver must see its autopilot run %s: %v", recvTask, recvIDs)
	}
	if recvIDs[pubTask] || recvIDs[orphanTask] {
		t.Fatalf("receiver page leaked publisher/no-context runs: %v", recvIDs)
	}

	pubIDs := ids(list(pubWS, pubOwner))
	if !pubIDs[pubTask] || !pubIDs[orphanTask] {
		t.Fatalf("publisher must see its own runs: %v", pubIDs)
	}
	if pubIDs[recvTask] {
		t.Fatalf("receiver-workspace run leaked into the publisher's history: %v", pubIDs)
	}
}

// seedCostAutopilotTaskNoUsage is seedCostAutopilotRun without a task_usage row,
// for history-visibility tests that do not roll up usage.
func seedCostAutopilotTaskNoUsage(t *testing.T, agentID, runtimeID, autopilotWS string) string {
	t.Helper()
	var autopilotID, runID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO autopilot (workspace_id, title, assignee_id, created_by_type, created_by_id)
		VALUES ($1, 'history autopilot', $2, 'member', $3)
		RETURNING id
	`, autopilotWS, agentID, testUserID).Scan(&autopilotID); err != nil {
		t.Fatalf("insert autopilot: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM autopilot WHERE id = $1`, autopilotID)
	})
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO autopilot_run (autopilot_id, source, status)
		VALUES ($1, 'manual', 'running')
		RETURNING id
	`, autopilotID).Scan(&runID); err != nil {
		t.Fatalf("insert autopilot run: %v", err)
	}
	return dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":       runtimeID,
		"autopilot_run_id": runID,
	})
}

// TestShareUsageAutopilotAttributionIsGlobal covers the `is_global` half of
// AC2. A global agent reaches every workspace WITHOUT a share row, but the
// attribution queries are agent-scoped (`agent.workspace_id` / `atq.agent_id`),
// so the third key needs no global branch: a receiver's autopilot run appears
// in the publisher's `shared_*` segment and in the receiver's run history
// exactly as it does for a shared agent.
//
// The summary's target-row set is a separate, pre-existing policy for global
// agents (only live shares are listed, because there is no share record to
// revoke and therefore no `revoked` label); that is why this test asserts the
// dashboard/history path and the empty summary row set instead of inventing a
// share row. It is a row-set boundary, not a different attribution rule.
func TestShareUsageAutopilotAttributionIsGlobal(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	pubWS, pubOwner := seedWorkspace(t, "cost-autopilot-global-pub")
	recvWS, _ := seedWorkspace(t, "cost-autopilot-global-recv")
	runtimeID := dbfx.Runtime(t, "cost-autopilot-global-runtime", testutil.Cols{"workspace_id": pubWS})
	agentID := dbfx.Agent(t, "cost-autopilot-global-agent", runtimeID, testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
		"is_global":    true,
	})

	const model = "cost-autopilot-global-model"
	recvTask := seedCostAutopilotRun(t, agentID, runtimeID, recvWS, "", model, 600, 60, 2_000_000_000)
	rollUpHourlyUsage(t)

	daily := getUsageDaily(t, pubOwner, pubWS)
	row := findDailyRow(t, daily, model)
	if row.SharedTaskCount != 1 || row.SharedInputTokens != 600 || row.SharedOutput != 60 {
		t.Fatalf("is_global receiver autopilot must appear in the publisher's shared segment: %+v", row)
	}
	if row.CostUSDTicks != 2_000_000_000 {
		t.Fatalf("the publisher carried the runtime cost: %+v", row)
	}

	// Receiver history: the same agent-scoped context filter, no share required.
	req := newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks", nil)
	req = withURLParam(req, "id", agentID)
	req = withWorkspaceMemberContextFor(t, req, recvWS, testUserID)
	rec := httptest.NewRecorder()
	testHandler.ListAgentTasks(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("receiver list for is_global agent: %d %s", rec.Code, rec.Body.String())
	}
	var tasks []AgentTaskResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &tasks); err != nil {
		t.Fatalf("decode tasks: %v", err)
	}
	if len(tasks) != 1 || tasks[0].ID != recvTask {
		t.Fatalf("receiver tasks = %+v, want only %s", tasks, recvTask)
	}

	// Pre-existing row-set policy: without a live share a global agent has no
	// summary target row; the run is still counted by the dashboard above.
	api := &sharing.API{Q: testHandler.Queries}
	usageRec, entries := shareUsageEntries(t, api, pubWS, pubOwner, agentID)
	if usageRec.Code != http.StatusOK {
		t.Fatalf("share usage for global agent: %d %s", usageRec.Code, usageRec.Body.String())
	}
	if len(entries) != 0 {
		t.Fatalf("global agent without a live share has no summary row, got %+v", entries)
	}
}
