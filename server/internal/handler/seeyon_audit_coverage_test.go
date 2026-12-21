// Audit coverage for retries and issue wakeups (sub-requirement 11).
//
// AC1..AC6 of the spec: every path that assembles a credential overlay now
// also records task_variable_use, wakeups carry the overlay at all, and a
// missing variable blocks that firing instead of waking the agent without its
// credentials. These run against the real database because inheritance,
// fail-closed last_error and the audit endpoint are all SQL-visible behavior.
package handler

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/variables"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type variableAuditRow struct {
	Name   string
	UserID string
}

// variableAuditRows lists the append-only audit rows a task wrote.
func variableAuditRows(t *testing.T, taskID string) []variableAuditRow {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT name, user_id::text FROM task_variable_use WHERE task_id = $1 ORDER BY name
	`, taskID)
	if err != nil {
		t.Fatalf("load variable audit rows for %s: %v", taskID, err)
	}
	defer rows.Close()
	var out []variableAuditRow
	for rows.Next() {
		var row variableAuditRow
		if err := rows.Scan(&row.Name, &row.UserID); err != nil {
			t.Fatalf("scan variable audit row: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate variable audit rows: %v", err)
	}
	return out
}

// wakeupTaskForRule returns the run a wakeup rule created, if any.
func wakeupTaskForRule(t *testing.T, issueID string, ruleID pgtype.UUID) (string, []byte) {
	t.Helper()
	var taskID string
	var overlay []byte
	if err := testPool.QueryRow(context.Background(), `
		SELECT id, COALESCE(runtime_credential_overlay, '{}'::jsonb)
		FROM agent_task_queue
		WHERE issue_id = $1 AND context->>'wakeup_id' = $2
		ORDER BY created_at DESC LIMIT 1
	`, issueID, util.UUIDToString(ruleID)).Scan(&taskID, &overlay); err != nil {
		t.Fatalf("load wakeup task for rule %s: %v", util.UUIDToString(ruleID), err)
	}
	return taskID, overlay
}

// createWakeupRule creates one manual wakeup subscription on issueID.
func createWakeupRule(t *testing.T, svc *service.IssueWakeupService, issueID string) string {
	t.Helper()
	svcAgentID := handlerTestAgentForIssue(t, issueID)
	rule, err := svc.Create(context.Background(), util.MustParseUUID(issueID), util.MustParseUUID(testUserID), pgtype.UUID{}, service.WakeupInput{
		AgentID: svcAgentID, Instruction: "Handle the issue", Kind: "event",
		EventTypes: []string{"comment.created"},
	})
	if err != nil {
		t.Fatalf("create wakeup rule: %v", err)
	}
	return util.UUIDToString(rule.ID)
}

// handlerTestAgentForIssue loads the assignee agent of an issue created for
// these audit tests.
func handlerTestAgentForIssue(t *testing.T, issueID string) string {
	t.Helper()
	issue, err := testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue %s: %v", issueID, err)
	}
	if !issue.AssigneeID.Valid {
		t.Fatalf("issue %s has no assignee", issueID)
	}
	return util.UUIDToString(issue.AssigneeID)
}

// AC1: an automatic retry inherits the parent overlay, and the child records
// the same variable names in the same transaction.
func TestAuditCoverageAC1AutoRetryWritesAudit(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "audit-ac1", "deploy with $SHARE_TOKEN")
	setConfirmationVariable(t, "SHARE_TOKEN", "share-secret")
	issueID := dbfx.Issue(t, "audit auto retry", testutil.Cols{
		"workspace_id": recvWS, "assignee_type": "agent", "assignee_id": agentID,
	})
	issue, err := testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}
	parent, err := testHandler.TaskService.EnqueueTaskForIssueByActor(context.Background(), issue, util.MustParseUUID(testUserID))
	if err != nil {
		t.Fatalf("enqueue parent: %v", err)
	}
	// A folded run can also have earlier audit entries with the same name.
	prior := dbfx.User(t, "Earlier sender", "prior-audit-retry@test.invalid")
	seedCredentialUse(t, uuidToString(parent.ID), prior, "SHARE_TOKEN", testutil.Raw("now() - interval '1 hour'"))
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent_task_queue SET status = 'dispatched' WHERE id = $1`, util.UUIDToString(parent.ID)); err != nil {
		t.Fatalf("dispatch parent: %v", err)
	}
	if _, _, err := testHandler.TaskService.FailTaskWithTransition(context.Background(),
		parent.ID, protocol.TaskFailRequest{Error: "timed out", FailureReason: "timeout"}); err != nil {
		t.Fatalf("fail parent: %v", err)
	}

	var childID string
	var childOverlay []byte
	if err := testPool.QueryRow(context.Background(), `
		SELECT id, COALESCE(runtime_credential_overlay, '{}'::jsonb)
		FROM agent_task_queue WHERE parent_task_id = $1
	`, util.UUIDToString(parent.ID)).Scan(&childID, &childOverlay); err != nil {
		t.Fatalf("load retry child: %v", err)
	}
	creds, err := testHandler.Variables.OpenOverlay(childOverlay)
	if err != nil {
		t.Fatalf("open retry overlay: %v", err)
	}
	if creds["SHARE_TOKEN"] != "share-secret" {
		t.Fatalf("retry overlay = %v, want the inherited value", creds)
	}

	rows := variableAuditRows(t, childID)
	if len(rows) != 1 || rows[0].Name != "SHARE_TOKEN" || rows[0].UserID != testUserID {
		t.Fatalf("retry audit rows = %+v, want one SHARE_TOKEN row for %s", rows, testUserID)
	}
	var sameVariable bool
	dbfx.QueryRow(t, `SELECT child.variable_id = original.variable_id FROM task_variable_use child
        JOIN task_variable_use original ON child.user_id=original.user_id AND child.name=original.name
        WHERE child.task_id=$1 AND original.task_id=$2`, childID, parent.ID).Scan(&sameVariable)
	if !sameVariable {
		t.Fatal("retry inherited the previous sender's variable ID")
	}
}

// dbAgentForAudit loads an agent row by id.
func dbAgentForAudit(t *testing.T, agentID string) (agent db.Agent) {
	t.Helper()
	got, err := testHandler.Queries.GetAgent(context.Background(), util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("load agent %s: %v", agentID, err)
	}
	return got
}

// AC3: a wakeup run carries the rule creator's sealed values and records the
// audit row in the same transaction as the task.
func TestAuditCoverageAC3WakeupCarriesCredentialsAndWritesAudit(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "audit-ac3", "handle $WAKEUP_TOKEN")
	setConfirmationVariable(t, "WAKEUP_TOKEN", "wakeup-secret")
	issueID := dbfx.Issue(t, "audit wakeup credentials", testutil.Cols{
		"workspace_id": recvWS, "assignee_type": "agent", "assignee_id": agentID,
	})
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	ruleID := createWakeupRule(t, svc, issueID)
	if err := svc.Trigger(context.Background(), util.MustParseUUID(issueID), util.MustParseUUID(ruleID), util.MustParseUUID(testUserID)); err != nil {
		t.Fatalf("trigger wakeup: %v", err)
	}

	taskID, overlay := wakeupTaskForRule(t, issueID, util.MustParseUUID(ruleID))
	creds, err := testHandler.Variables.OpenOverlay(overlay)
	if err != nil {
		t.Fatalf("open wakeup overlay: %v", err)
	}
	if creds["WAKEUP_TOKEN"] != "wakeup-secret" {
		t.Fatalf("wakeup overlay = %v, want the creator's value", creds)
	}
	rows := variableAuditRows(t, taskID)
	if len(rows) != 1 || rows[0].Name != "WAKEUP_TOKEN" || rows[0].UserID != testUserID {
		t.Fatalf("wakeup audit rows = %+v, want one WAKEUP_TOKEN row for %s", rows, testUserID)
	}
}

// AC4: a wakeup that needs a variable it cannot assemble creates no task,
// records why on the rule, and leaves the rule enabled.
func TestAuditCoverageAC4WakeupMissingVariableFailsClosed(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "audit-ac4", "handle $WAKEUP_MISSING")
	issueID := dbfx.Issue(t, "audit wakeup fail closed", testutil.Cols{
		"workspace_id": recvWS, "assignee_type": "agent", "assignee_id": agentID,
	})
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	ruleID := createWakeupRule(t, svc, issueID)
	if err := svc.Trigger(context.Background(), util.MustParseUUID(issueID), util.MustParseUUID(ruleID), util.MustParseUUID(testUserID)); err != nil {
		t.Fatalf("trigger wakeup: %v", err)
	}

	var runs int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND context->>'wakeup_id' = $2
	`, issueID, ruleID).Scan(&runs); err != nil {
		t.Fatalf("count wakeup runs: %v", err)
	}
	if runs != 0 {
		t.Fatalf("missing variable created %d wakeup runs, want 0", runs)
	}
	rule, err := testHandler.Queries.GetIssueWakeup(context.Background(), db.GetIssueWakeupParams{
		ID: util.MustParseUUID(ruleID), WorkspaceID: util.MustParseUUID(recvWS),
	})
	if err != nil {
		t.Fatalf("load rule: %v", err)
	}
	if !rule.Enabled || rule.DisabledAt.Valid {
		t.Fatalf("rule = enabled:%t disabled_at:%v, want still enabled", rule.Enabled, rule.DisabledAt)
	}
	if !rule.LastError.Valid || !strings.Contains(rule.LastError.String, "WAKEUP_MISSING") {
		t.Fatalf("last_error = %q, want the missing variable name", rule.LastError.String)
	}

	// The blocked firing kept the rule and its pending receipts, so the next
	// firing starts the run once the member configures the value (test-basis
	// AC4 step 3 / spec AU-3).
	setConfirmationVariable(t, "WAKEUP_MISSING", "recovered-secret")
	if err := svc.Trigger(context.Background(), util.MustParseUUID(issueID), util.MustParseUUID(ruleID), util.MustParseUUID(testUserID)); err != nil {
		t.Fatalf("trigger wakeup after configuring the variable: %v", err)
	}
	recoveredID, recoveredOverlay := wakeupTaskForRule(t, issueID, util.MustParseUUID(ruleID))
	creds, err := testHandler.Variables.OpenOverlay(recoveredOverlay)
	if err != nil {
		t.Fatalf("open recovered wakeup overlay: %v", err)
	}
	if creds["WAKEUP_MISSING"] != "recovered-secret" {
		t.Fatalf("recovered wakeup overlay = %v, want the configured value", creds)
	}
	if rows := variableAuditRows(t, recoveredID); len(rows) != 1 || rows[0].Name != "WAKEUP_MISSING" || rows[0].UserID != testUserID {
		t.Fatalf("recovered wakeup audit rows = %+v, want one WAKEUP_MISSING row for %s", rows, testUserID)
	}
	recovered, err := testHandler.Queries.GetIssueWakeup(context.Background(), db.GetIssueWakeupParams{
		ID: util.MustParseUUID(ruleID), WorkspaceID: util.MustParseUUID(recvWS),
	})
	if err != nil {
		t.Fatalf("reload rule after recovery: %v", err)
	}
	if recovered.LastError.Valid {
		t.Fatalf("last_error = %q after a successful firing, want cleared", recovered.LastError.String)
	}
}

// AC5: runs that reference no variables stay exactly as before — no overlay,
// no audit rows — for both the retry and the wakeup path.
func TestAuditCoverageAC5NoReferencesProduceNoAuditRows(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "audit-ac5", "summarize the issue")
	issueID := dbfx.Issue(t, "audit no references", testutil.Cols{
		"workspace_id": recvWS, "assignee_type": "agent", "assignee_id": agentID,
	})
	issue, err := testHandler.Queries.GetIssue(context.Background(), util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}
	parent, err := testHandler.TaskService.EnqueueTaskForIssueByActor(context.Background(), issue, util.MustParseUUID(testUserID))
	if err != nil {
		t.Fatalf("enqueue parent: %v", err)
	}
	if _, err := testPool.Exec(context.Background(),
		`UPDATE agent_task_queue SET status = 'dispatched' WHERE id = $1`, util.UUIDToString(parent.ID)); err != nil {
		t.Fatalf("dispatch parent: %v", err)
	}
	if _, _, err := testHandler.TaskService.FailTaskWithTransition(context.Background(),
		parent.ID, protocol.TaskFailRequest{Error: "timed out", FailureReason: "timeout"}); err != nil {
		t.Fatalf("fail parent: %v", err)
	}
	var childID string
	var childOverlay []byte
	if err := testPool.QueryRow(context.Background(), `
		SELECT id, COALESCE(runtime_credential_overlay, '{}'::jsonb)
		FROM agent_task_queue WHERE parent_task_id = $1
	`, util.UUIDToString(parent.ID)).Scan(&childID, &childOverlay); err != nil {
		t.Fatalf("load retry child: %v", err)
	}
	if len(childOverlay) > 0 && string(childOverlay) != "{}" {
		t.Fatalf("no-reference retry overlay = %s, want none", childOverlay)
	}
	if rows := variableAuditRows(t, childID); len(rows) != 0 {
		t.Fatalf("no-reference retry audit rows = %+v, want none", rows)
	}

	// Same for a wakeup whose agent references nothing.
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	wakeupIssueID := dbfx.Issue(t, "audit no references wakeup", testutil.Cols{
		"workspace_id": recvWS, "assignee_type": "agent", "assignee_id": agentID,
	})
	ruleID := createWakeupRule(t, svc, wakeupIssueID)
	if err := svc.Trigger(context.Background(), util.MustParseUUID(wakeupIssueID), util.MustParseUUID(ruleID), util.MustParseUUID(testUserID)); err != nil {
		t.Fatalf("trigger wakeup: %v", err)
	}
	wakeupTaskID, wakeupOverlay := wakeupTaskForRule(t, wakeupIssueID, util.MustParseUUID(ruleID))
	if len(wakeupOverlay) > 0 && string(wakeupOverlay) != "{}" {
		t.Fatalf("no-reference wakeup overlay = %s, want none", wakeupOverlay)
	}
	if rows := variableAuditRows(t, wakeupTaskID); len(rows) != 0 {
		t.Fatalf("no-reference wakeup audit rows = %+v, want none", rows)
	}
}

// AC6: the credential-usage endpoint lists the retry and wakeup runs created
// through the new paths inside its window. The retry parent is staged without
// audit rows, so the row proving the retry path is the child's.
func TestAuditCoverageAC6CredentialUsageListsWakeupAndRetry(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "audit-ac6", "handle $WAKEUP_TOKEN")
	setConfirmationVariable(t, "WAKEUP_TOKEN", "wakeup-secret")

	// Retry: stage a dispatched parent whose overlay exists but whose audit was
	// never written (an older run). The child must inherit and audit it.
	issueID := dbfx.Issue(t, "audit endpoint retry", testutil.Cols{
		"workspace_id": recvWS, "assignee_type": "agent", "assignee_id": agentID,
	})
	sealed, err := testHandler.Variables.SealOverlay(&variables.Overlay{
		Credentials: map[string]string{"WAKEUP_TOKEN": "wakeup-secret"},
	})
	if err != nil {
		t.Fatalf("seal parent overlay: %v", err)
	}
	var runtimeID string
	if err := testPool.QueryRow(context.Background(),
		`SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&runtimeID); err != nil {
		t.Fatalf("load agent runtime: %v", err)
	}
	var parentID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, runtime_credential_overlay
		) VALUES ($1, $2, $3, 'dispatched', 0, $4, $4, $5)
		RETURNING id
	`, agentID, runtimeID, issueID, testUserID, sealed).Scan(&parentID); err != nil {
		t.Fatalf("insert retry parent: %v", err)
	}
	if _, _, err := testHandler.TaskService.FailTaskWithTransition(context.Background(),
		util.MustParseUUID(parentID), protocol.TaskFailRequest{Error: "timed out", FailureReason: "timeout"}); err != nil {
		t.Fatalf("fail parent: %v", err)
	}
	var retryID string
	if err := testPool.QueryRow(context.Background(),
		`SELECT id FROM agent_task_queue WHERE parent_task_id = $1`, parentID).Scan(&retryID); err != nil {
		t.Fatalf("load retry child: %v", err)
	}
	if rows := variableAuditRows(t, retryID); len(rows) != 1 {
		t.Fatalf("retry audit rows = %+v, want one inherited row", rows)
	}
	// Wakeup: a real rule firing on another issue in the same workspace.
	wakeupIssueID := dbfx.Issue(t, "audit endpoint wakeup", testutil.Cols{
		"workspace_id": recvWS, "assignee_type": "agent", "assignee_id": agentID,
	})
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	ruleID := createWakeupRule(t, svc, wakeupIssueID)
	if err := svc.Trigger(context.Background(), util.MustParseUUID(wakeupIssueID), util.MustParseUUID(ruleID), util.MustParseUUID(testUserID)); err != nil {
		t.Fatalf("trigger wakeup: %v", err)
	}
	if _, overlay := wakeupTaskForRule(t, wakeupIssueID, util.MustParseUUID(ruleID)); len(overlay) == 0 {
		t.Fatal("wakeup task has no credential overlay")
	}

	member := loadMemberRow(t, recvWS, testUserID)
	rec, body := callCredentialUsage(t, recvWS, member, "")
	if rec.Code != 200 {
		t.Fatalf("credential usage = %d %s", rec.Code, rec.Body.String())
	}
	// One row for the retry child, one for the wakeup run. The retry parent has
	// no audit row and the initial enqueue never ran, so the retry row is what
	// makes the retry path visible.
	if body.Summary.Tasks != 2 {
		t.Fatalf("summary.tasks = %d, want 2 (retry child + wakeup run)", body.Summary.Tasks)
	}
	names := map[string]bool{}
	for _, entry := range body.Entries {
		for _, name := range entry.Variables {
			names[name] = true
		}
	}
	if !names["WAKEUP_TOKEN"] {
		t.Fatalf("entries do not carry the variable name: %+v", body.Entries)
	}
}

// systemWakeupPair creates a parent/child pair in workspaceID whose parent is
// assigned to agentID, so the child_done system rule targets that agent.
func systemWakeupPair(t *testing.T, workspaceID, agentID, label string) (parentID, childID string) {
	t.Helper()
	parentID = dbfx.Issue(t, "system wakeup parent "+label, testutil.Cols{
		"workspace_id": workspaceID, "status": "in_progress",
	})
	childID = dbfx.Issue(t, "system wakeup child "+label, testutil.Cols{
		"workspace_id": workspaceID, "status": "in_progress", "parent_issue_id": parentID,
	})
	t.Cleanup(func() {
		cleanupChildDoneIssue(childID)
		cleanupChildDoneIssue(parentID)
	})
	if _, err := testPool.Exec(context.Background(),
		`UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, parentID, agentID); err != nil {
		t.Fatalf("set parent assignee: %v", err)
	}
	return parentID, childID
}

// closeChildAndProcess records the baseline rule while the child is open, then
// closes the child and lets the system rule process that change.
func closeChildAndProcess(t *testing.T, svc *service.IssueWakeupService, parentID, childID string) {
	t.Helper()
	ctx := context.Background()
	if err := svc.ProcessChildEvents(ctx, util.MustParseUUID(parentID)); err != nil {
		t.Fatalf("process attached child event: %v", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE issue SET status = 'done' WHERE id = $1`, childID); err != nil {
		t.Fatalf("close child: %v", err)
	}
	if err := svc.ProcessChildEvents(ctx, util.MustParseUUID(parentID)); err != nil {
		t.Fatalf("process closed child event: %v", err)
	}
}

// systemWakeupState is the part of a child_done rule these cases assert on.
type systemWakeupState struct {
	Enabled    bool
	DisabledAt pgtype.Timestamptz
	LastError  pgtype.Text
}

// systemWakeupRule loads the child_done rule of an issue.
func systemWakeupRule(t *testing.T, issueID string) systemWakeupState {
	t.Helper()
	var state systemWakeupState
	if err := testPool.QueryRow(context.Background(), `
		SELECT enabled, disabled_at, last_error
		FROM issue_wakeup WHERE issue_id = $1 AND system_rule = 'child_done'
	`, issueID).Scan(&state.Enabled, &state.DisabledAt, &state.LastError); err != nil {
		t.Fatalf("load system wakeup rule: %v", err)
	}
	return state
}

// TestAuditCoverageSystemWakeupCarriesCredentials is the system-rule twin of
// AC3: the run-as member is used (created_by is NULL by construction), so the
// task carries the sealed value and the audit row lands in the same transaction.
func TestAuditCoverageSystemWakeupCarriesCredentials(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "audit-sys", "handle $SYS_TOKEN")
	setConfirmationVariable(t, "SYS_TOKEN", "sys-secret")
	parentID, childID := systemWakeupPair(t, recvWS, agentID, "credentials")
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	closeChildAndProcess(t, svc, parentID, childID)

	var taskID string
	var overlay []byte
	if err := testPool.QueryRow(context.Background(), `
		SELECT id, COALESCE(runtime_credential_overlay, '{}'::jsonb)
		FROM agent_task_queue
		WHERE issue_id = $1 AND context->>'wakeup_system' = 'child_done'
		ORDER BY created_at DESC LIMIT 1
	`, parentID).Scan(&taskID, &overlay); err != nil {
		t.Fatalf("load system wakeup task: %v", err)
	}
	creds, err := testHandler.Variables.OpenOverlay(overlay)
	if err != nil {
		t.Fatalf("open system wakeup overlay: %v", err)
	}
	if creds["SYS_TOKEN"] != "sys-secret" {
		t.Fatalf("system wakeup overlay = %v, want the run-as member's value", creds)
	}
	rows := variableAuditRows(t, taskID)
	if len(rows) != 1 || rows[0].Name != "SYS_TOKEN" || rows[0].UserID != testUserID {
		t.Fatalf("system wakeup audit rows = %+v, want one SYS_TOKEN row for %s", rows, testUserID)
	}
	if state := systemWakeupRule(t, parentID); !state.Enabled || state.DisabledAt.Valid || state.LastError.Valid {
		t.Fatalf("system rule = enabled:%t disabled_at:%v last_error:%q, want on and clear",
			state.Enabled, state.DisabledAt, state.LastError.String)
	}
}

// TestAuditCoverageSystemWakeupMissingVariableFailsClosed is the system-rule
// twin of AC4: an unresolvable reference skips that firing, records why on the
// rule, and leaves it enabled.
func TestAuditCoverageSystemWakeupMissingVariableFailsClosed(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wireVariables(t)
	recvWS, agentID := seedConfirmationAgent(t, "audit-sys-missing", "handle $SYS_MISSING")
	parentID, childID := systemWakeupPair(t, recvWS, agentID, "missing")
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	closeChildAndProcess(t, svc, parentID, childID)

	var runs int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND context->>'wakeup_system' = 'child_done'
	`, parentID).Scan(&runs); err != nil {
		t.Fatalf("count system wakeup runs: %v", err)
	}
	if runs != 0 {
		t.Fatalf("missing variable created %d system wakeup runs, want 0", runs)
	}
	state := systemWakeupRule(t, parentID)
	if !state.Enabled || state.DisabledAt.Valid {
		t.Fatalf("system rule = enabled:%t disabled_at:%v, want still enabled", state.Enabled, state.DisabledAt)
	}
	if !state.LastError.Valid || !strings.Contains(state.LastError.String, "SYS_MISSING") {
		t.Fatalf("system rule last_error = %q, want the missing variable name", state.LastError.String)
	}
}

// Changing a queued comment's originator must replace the sealed personal
// variables on the same task, including when a reassignment coalesces.
func TestSeeyonQueuedCommentCredentialsFollowOriginator(t *testing.T) {
	for _, method := range []string{"merge", "reassign"} {
		t.Run(method, func(t *testing.T) {
			wireVariables(t)
			target := createHandlerTestAgent(t, "Merge credentials target "+method, []byte("[]"))
			dbfx.Exec(t, "UPDATE agent SET instructions='review with $MERGE_TOKEN' WHERE id=$1", target)
			setConfirmationVariable(t, "MERGE_TOKEN", "new-value")
			old := dbfx.User(t, "Old sender", "old-"+method+"@test.invalid")
			issue := dbfx.Issue(t, "Merged variable credentials")
			c1 := dbfx.Comment(t, issue, "first", testutil.Cols{"author_id": old})
			c2 := dbfx.Comment(t, issue, "new comment", testutil.Cols{"parent_id": c1})
			queued := dbfx.Task(t, target, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": issue, "status": "queued", "trigger_comment_id": c1, "originator_user_id": old, "accountable_user_id": old, "runtime_credential_overlay": []byte(`{"stale":true}`)})
			dbfx.Cleanup(t, "DELETE FROM task_variable_use WHERE task_id=$1", queued)
			if method == "reassign" {
				source := createHandlerTestAgent(t, "Merge credentials source", []byte("[]"))
				task := dbfx.Task(t, source, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": issue, "status": "queued", "trigger_comment_id": c2})
				testutil.Call(t, testHandler.ReassignTaskByUser, withChatTestWorkspaceCtx(t, reassignTaskRequest(testUserID, task, target))).Want(200)
			} else {
				agent, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(target))
				if err != nil {
					t.Fatal(err)
				}
				result := testHandler.mergeCommentIntoPendingTask(t.Context(), db.Issue{WorkspaceID: parseUUID(testWorkspaceID), ID: parseUUID(issue)}, commentAgentTrigger{Agent: agent, Source: commentTriggerSourceIssueAssignee}, commentDeliveryRecordForTest(t, parseUUID(c2), agent.ID), pgtype.Text{})
				if result != commentMergeSucceeded {
					t.Fatalf("merge result=%d", result)
				}
			}
			row, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(queued))
			if err != nil {
				t.Fatal(err)
			}
			values, err := testHandler.Variables.OpenOverlay(row.RuntimeCredentialOverlay)
			if err != nil || values["MERGE_TOKEN"] != "new-value" || row.OriginatorUserID != parseUUID(testUserID) {
				t.Fatalf("stale credential overlay or wrong human: %v", err)
			}
			if uses := variableAuditRows(t, queued); len(uses) != 1 || uses[0].UserID != testUserID {
				t.Fatalf("audit=%v", uses)
			}
		})
	}
}
