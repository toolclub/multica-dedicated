// Credential destination audit endpoint (sub-requirement 10).
//
// These are the AC1..AC4 cases from the spec. They run against the real
// database because the two rules that matter — "only another workspace's
// agent" and "a member only sees their own rows" — live in SQL; a fake query
// layer would assert nothing.
package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/seeyon/sharing"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// credentialUsageWire mirrors the endpoint contract. It deliberately does not
// include a task id or a status: AC1 asserts the response has no such field.
type credentialUsageWire struct {
	Summary struct {
		Tasks     int `json:"tasks"`
		Members   int `json:"members"`
		Variables int `json:"variables"`
	} `json:"summary"`
	Entries []struct {
		UsedAt                 string   `json:"used_at"`
		UserID                 string   `json:"user_id"`
		UserName               *string  `json:"user_name"`
		AgentID                string   `json:"agent_id"`
		AgentName              string   `json:"agent_name"`
		PublisherWorkspaceID   string   `json:"publisher_workspace_id"`
		PublisherWorkspaceName string   `json:"publisher_workspace_name"`
		Variables              []string `json:"variables"`
	} `json:"entries"`
}

// callCredentialUsage invokes the handler with a workspace/member context, the
// way the router's membership middleware would. days is appended only when the
// case is about the window.
func callCredentialUsage(t *testing.T, wsID string, member db.Member, days string) (*httptest.ResponseRecorder, credentialUsageWire) {
	t.Helper()
	path := "/api/sharing/credential-usage"
	if days != "" {
		path += "?days=" + days
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), wsID, member))
	rec := httptest.NewRecorder()
	api := &sharing.API{Q: testHandler.Queries}
	api.CredentialUsage(rec, req)
	var body credentialUsageWire
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode credential usage body %q: %v", rec.Body.String(), err)
		}
	}
	return rec, body
}

// auditTaskCols fills the columns every agent_task_queue row needs in these
// fixtures and overlays the case-specific ones.
func auditTaskCols(over testutil.Cols) testutil.Cols {
	cols := testutil.Cols{"runtime_id": testRuntimeID}
	for k, v := range over {
		cols[k] = v
	}
	// Migration 197 requires the accountable user to match the originator
	// whenever one is set; these fixtures never model a delegated run.
	if originator, ok := cols["originator_user_id"]; ok {
		if _, set := cols["accountable_user_id"]; !set {
			cols["accountable_user_id"] = originator
		}
	}
	return cols
}

// seedCredentialUse appends one audit row. usedAt is a SQL expression so a case
// can place the use outside the current window.
func seedCredentialUse(t *testing.T, taskID, userID, name string, usedAt testutil.Raw) {
	t.Helper()
	dbfx.InsertNoID(t, "task_variable_use", testutil.Cols{
		"task_id":     taskID,
		"name":        name,
		"user_id":     userID,
		"variable_id": testutil.Raw("gen_random_uuid()"),
		"used_at":     usedAt,
	}, "task_id = $1", taskID)
}

// seedCredentialAuditPublisher creates the workspace that owns the agent the
// credentials go to.
func seedCredentialAuditPublisher(t *testing.T, slug string) (workspaceID, ownerID string) {
	return seedWorkspace(t, slug)
}

// TestCredentialUsageOwnerSeesAllMembers is AC1 (and the shape part of AC3):
// an owner sees every member's outbound use, aggregated per task, with the
// variable NAMES and nothing else.
func TestCredentialUsageOwnerSeesAllMembers(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID, ownerID := seedWorkspace(t, "credential-audit-owner")
	owner := loadMemberRow(t, wsID, ownerID)
	memberA := testUserID
	memberB := addWorkspaceMember(t, wsID, "credential-audit-b@multica.test", "member")

	publisherWS, publisherOwner := seedCredentialAuditPublisher(t, "credential-audit-publisher")
	agent := dbfx.Agent(t, "credential-audit-agent", testRuntimeID, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     publisherOwner,
	})

	issueA := dbfx.Issue(t, "audit issue A", testutil.Cols{"workspace_id": wsID, "creator_id": memberA})
	taskA := dbfx.Task(t, agent, auditTaskCols(testutil.Cols{
		"issue_id":           issueA,
		"originator_user_id": memberA,
		"trigger_summary":    "secret-trigger-content",
		"context":            testutil.Raw(`'{"secret":"task-context-value"}'::jsonb`),
	}))
	seedCredentialUse(t, taskA, memberA, "OPS_TOKEN", testutil.Raw("now() - interval '2 days'"))
	seedCredentialUse(t, taskA, memberA, "GITLAB_TOKEN", testutil.Raw("now() - interval '2 days'"))

	issueB := dbfx.Issue(t, "audit issue B", testutil.Cols{"workspace_id": wsID, "creator_id": memberB})
	taskB := dbfx.Task(t, agent, auditTaskCols(testutil.Cols{
		"issue_id":           issueB,
		"originator_user_id": memberB,
	}))
	// The audit row keeps the name written at dispatch time. A later rename in
	// user_variable must not rewrite history (CU-5 / review_focus).
	variableID := dbfx.Insert(t, "user_variable", testutil.Cols{
		"user_id":    memberB,
		"name":       "RENAMED_TOKEN",
		"ciphertext": []byte("not-a-real-ciphertext"),
		"created_by": memberB,
	})
	seedCredentialUse(t, taskB, memberB, "GITLAB_TOKEN", testutil.Raw("now() - interval '3 days'"))
	dbfx.Exec(t, "UPDATE task_variable_use SET variable_id = $1 WHERE task_id = $2", variableID, taskB)

	rec, body := callCredentialUsage(t, wsID, owner, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner 调凭据去向应 200，got %d %s", rec.Code, rec.Body.String())
	}
	if len(body.Entries) != 2 {
		t.Fatalf("owner 应看到 2 条（两名成员各一），got %d: %s", len(body.Entries), rec.Body.String())
	}
	if body.Summary.Tasks != 2 || body.Summary.Members != 2 || body.Summary.Variables != 2 {
		t.Fatalf("summary 应为 {tasks:2 members:2 variables:2}，got %+v", body.Summary)
	}

	byUser := map[string]int{}
	for i, entry := range body.Entries {
		byUser[entry.UserID] = i
		// One task's two uses collapse into ONE row whose names are sorted.
		if entry.AgentID != agent || entry.AgentName != "credential-audit-agent" {
			t.Fatalf("entry[%d] 智能体字段错误: %+v", i, entry)
		}
		if entry.PublisherWorkspaceID != publisherWS || entry.PublisherWorkspaceName != "credential-audit-publisher" {
			t.Fatalf("entry[%d] 发布方工作区字段错误: %+v", i, entry)
		}
		if entry.UsedAt == "" {
			t.Fatalf("entry[%d] 缺 used_at: %+v", i, entry)
		}
	}
	a := body.Entries[byUser[memberA]]
	if !slices.Equal(a.Variables, []string{"GITLAB_TOKEN", "OPS_TOKEN"}) {
		t.Fatalf("member A 变量名应去重且排序，got %v", a.Variables)
	}
	b := body.Entries[byUser[memberB]]
	if !slices.Equal(b.Variables, []string{"GITLAB_TOKEN"}) {
		t.Fatalf("历史行应保留写入时的变量名（不是改名后的 RENAMED_TOKEN），got %v", b.Variables)
	}
	if b.UserName == nil || *b.UserName == "" {
		t.Fatalf("member B 应有显示名，got %+v", b.UserName)
	}

	// AC1/AC3: exactly these fields, no values, no task content, no publisher
	// task id. Decode into maps so an extra server field fails the test.
	var raw struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode raw entries: %v", err)
	}
	wantKeys := []string{
		"agent_id", "agent_name", "publisher_workspace_id",
		"publisher_workspace_name", "used_at", "user_id", "user_name", "variables",
	}
	for i, entry := range raw.Entries {
		got := make([]string, 0, len(entry))
		for k := range entry {
			got = append(got, k)
		}
		sort.Strings(got)
		if !slices.Equal(got, wantKeys) {
			t.Fatalf("entry[%d] 字段集应恰好为 %v，got %v", i, wantKeys, got)
		}
	}
	text := rec.Body.String()
	for _, forbidden := range []string{
		"not-a-real-ciphertext", "secret-trigger-content", "task-context-value",
		"audit issue A", "audit issue B", taskA, taskB, "task_id", "\"value\"", "ciphertext",
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("响应不应包含 %q: %s", forbidden, text)
		}
	}
}

// TestCredentialUsageMemberSeesOnlySelf is AC2. Removing the viewer_user_id
// predicate from the query makes this test red (mutation ① in the change).
func TestCredentialUsageMemberSeesOnlySelf(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID, ownerID := seedWorkspace(t, "credential-audit-member")
	owner := loadMemberRow(t, wsID, ownerID)
	member := loadMemberRow(t, wsID, testUserID)
	other := addWorkspaceMember(t, wsID, "credential-audit-other@multica.test", "member")

	publisherWS, publisherOwner := seedCredentialAuditPublisher(t, "credential-audit-member-publisher")
	agent := dbfx.Agent(t, "credential-audit-member-agent", testRuntimeID, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     publisherOwner,
	})
	// Distinct variable names per member: the member's summary.variables must
	// count only their own names, so a shared name would hide a wrong filter.
	for _, use := range []struct {
		userID string
		token  string
	}{
		{testUserID, "SELF_TOKEN"},
		{other, "OTHER_TOKEN"},
	} {
		issue := dbfx.Issue(t, "audit member issue", testutil.Cols{"workspace_id": wsID, "creator_id": use.userID})
		task := dbfx.Task(t, agent, auditTaskCols(testutil.Cols{
			"issue_id":           issue,
			"originator_user_id": use.userID,
		}))
		seedCredentialUse(t, task, use.userID, use.token, testutil.Raw("now() - interval '1 day'"))
	}

	rec, body := callCredentialUsage(t, wsID, member, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("成员读自己的凭据去向应 200，got %d %s", rec.Code, rec.Body.String())
	}
	if len(body.Entries) != 1 {
		t.Fatalf("普通成员只应看到自己的 1 行，got %d: %s", len(body.Entries), rec.Body.String())
	}
	if body.Entries[0].UserID != testUserID {
		t.Fatalf("成员看到的行必须属于自己，got user_id=%s", body.Entries[0].UserID)
	}
	if body.Summary.Tasks != 1 || body.Summary.Members != 1 || body.Summary.Variables != 1 {
		t.Fatalf("成员 summary 应为 {tasks:1 members:1 variables:1}，got %+v", body.Summary)
	}
	if !slices.Equal(body.Entries[0].Variables, []string{"SELF_TOKEN"}) {
		t.Fatalf("成员只应看到自己的变量名，got %v", body.Entries[0].Variables)
	}

	// The owner sees both rows through the same query with no member filter,
	// and the aggregate covers both members' variable names.
	ownerRec, ownerBody := callCredentialUsage(t, wsID, owner, "")
	if ownerRec.Code != http.StatusOK || len(ownerBody.Entries) != 2 {
		t.Fatalf("owner 应看到 2 行，got %d %s", ownerRec.Code, ownerRec.Body.String())
	}
	if ownerBody.Summary.Tasks != 2 || ownerBody.Summary.Members != 2 || ownerBody.Summary.Variables != 2 {
		t.Fatalf("owner summary 应为 {tasks:2 members:2 variables:2}，got %+v", ownerBody.Summary)
	}
}

// TestCredentialUsageScopesByPublisher is AC3: self-use stays invisible and a
// foreign global agent appears without needing a share row. Removing the
// publisher inequality makes this test red (mutation ② in the change).
func TestCredentialUsageScopesByPublisher(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID, ownerID := seedWorkspace(t, "credential-audit-scope")
	owner := loadMemberRow(t, wsID, ownerID)
	publisherWS, publisherOwner := seedCredentialAuditPublisher(t, "credential-audit-scope-publisher")

	foreign := dbfx.Agent(t, "foreign-agent", testRuntimeID, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     publisherOwner,
	})
	global := dbfx.Agent(t, "global-agent", testRuntimeID, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     publisherOwner,
		"is_global":    true,
	})
	local := dbfx.Agent(t, "local-agent", testRuntimeID, testutil.Cols{
		"workspace_id": wsID,
		"owner_id":     ownerID,
	})
	localGlobal := dbfx.Agent(t, "local-global-agent", testRuntimeID, testutil.Cols{
		"workspace_id": wsID,
		"owner_id":     ownerID,
		"is_global":    true,
	})

	issue := dbfx.Issue(t, "scope issue", testutil.Cols{"workspace_id": wsID, "creator_id": testUserID})
	for _, agentID := range []string{foreign, global, local, localGlobal} {
		task := dbfx.Task(t, agentID, auditTaskCols(testutil.Cols{
			"issue_id":           issue,
			"originator_user_id": testUserID,
		}))
		seedCredentialUse(t, task, testUserID, "SCOPE_TOKEN", testutil.Raw("now() - interval '1 day'"))
	}

	rec, body := callCredentialUsage(t, wsID, owner, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("scope case 应 200，got %d %s", rec.Code, rec.Body.String())
	}
	got := make([]string, 0, len(body.Entries))
	for _, entry := range body.Entries {
		got = append(got, entry.AgentName)
	}
	sort.Strings(got)
	want := []string{"foreign-agent", "global-agent"}
	if !slices.Equal(got, want) {
		t.Fatalf("只应出现跨区智能体（含全局），got %v want %v", got, want)
	}
}

// TestCredentialUsageContextAttribution covers the three context keys (CU-1):
// issue, chat session and run_only autopilot. A task with no context is
// unattributable and must not appear.
func TestCredentialUsageContextAttribution(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID, ownerID := seedWorkspace(t, "credential-audit-context")
	owner := loadMemberRow(t, wsID, ownerID)
	publisherWS, publisherOwner := seedCredentialAuditPublisher(t, "credential-audit-context-publisher")
	agent := dbfx.Agent(t, "context-agent", testRuntimeID, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     publisherOwner,
	})

	issue := dbfx.Issue(t, "context issue", testutil.Cols{"workspace_id": wsID, "creator_id": testUserID})
	chat := dbfx.ChatSession(t, agent, testutil.Cols{"workspace_id": wsID, "creator_id": testUserID})
	autopilotID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id":    wsID,
		"title":           "context autopilot",
		"assignee_id":     agent,
		"created_by_type": "member",
		"created_by_id":   ownerID,
	})
	runID := dbfx.Insert(t, "autopilot_run", testutil.Cols{
		"autopilot_id": autopilotID,
		"source":       "manual",
		// The column default ('pending') predates migration 079 and is no
		// longer an allowed status.
		"status": "completed",
	})

	for _, cols := range []testutil.Cols{
		{"issue_id": issue},
		{"chat_session_id": chat},
		{"autopilot_run_id": runID},
		{}, // no context: unattributable, must not appear
	} {
		cols["originator_user_id"] = testUserID
		// Completed: the partial unique index allows only one PENDING task per
		// issue/agent/thread, and several cases share the same issue.
		cols["status"] = "completed"
		task := dbfx.Task(t, agent, auditTaskCols(cols))
		seedCredentialUse(t, task, testUserID, "CONTEXT_TOKEN", testutil.Raw("now() - interval '1 day'"))
	}

	// review_focus: a task carrying BOTH an issue and an autopilot run, with
	// the two keys in different workspaces. COALESCE makes the issue win, so
	// the row is attributed exactly once, to the issue's workspace.
	publisherAutopilotID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id":    publisherWS,
		"title":           "publisher context autopilot",
		"assignee_id":     agent,
		"created_by_type": "member",
		"created_by_id":   publisherOwner,
	})
	publisherRunID := dbfx.Insert(t, "autopilot_run", testutil.Cols{
		"autopilot_id": publisherAutopilotID,
		"source":       "manual",
		"status":       "completed",
	})
	mixed := dbfx.Task(t, agent, auditTaskCols(testutil.Cols{
		"issue_id":           issue, // this workspace wins
		"autopilot_run_id":   publisherRunID,
		"originator_user_id": testUserID,
		"status":             "completed",
	}))
	seedCredentialUse(t, mixed, testUserID, "MIXED_TOKEN", testutil.Raw("now() - interval '3 hours'"))

	// The mirror case: the issue belongs to the publisher and the autopilot
	// run to this workspace. Issue precedence therefore hides the row — this
	// is what distinguishes COALESCE from an OR-based visibility filter.
	publisherIssue := dbfx.Issue(t, "publisher context issue", testutil.Cols{
		"workspace_id": publisherWS,
		"creator_id":   publisherOwner,
	})
	reverse := dbfx.Task(t, agent, auditTaskCols(testutil.Cols{
		"issue_id":           publisherIssue,
		"autopilot_run_id":   runID,
		"originator_user_id": testUserID,
		"status":             "completed",
	}))
	seedCredentialUse(t, reverse, testUserID, "REVERSE_MIXED_TOKEN", testutil.Raw("now() - interval '3 hours'"))

	rec, body := callCredentialUsage(t, wsID, owner, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("context case 应 200，got %d %s", rec.Code, rec.Body.String())
	}
	// issue + chat + autopilot + the issue-winning mixed row; the no-context
	// and issue-losing mixed rows stay out.
	if len(body.Entries) != 4 {
		t.Fatalf("应出现 4 行（issue/chat/autopilot/issue 优先的混合行），got %d: %s",
			len(body.Entries), rec.Body.String())
	}
	mixedSeen := 0
	for _, entry := range body.Entries {
		if slices.Equal(entry.Variables, []string{"MIXED_TOKEN"}) {
			mixedSeen++
		}
		if slices.Contains(entry.Variables, "REVERSE_MIXED_TOKEN") {
			t.Fatalf("issue 属发布方时该行不应出现（COALESCE 以 issue 优先），got %+v", entry)
		}
	}
	if mixedSeen != 1 {
		t.Fatalf("issue 属本区的混合行应恰好出现 1 次（不重复计），got %d", mixedSeen)
	}
}

// TestCredentialUsageWindowAndEmpty is AC4: the default window, the upper clamp
// (365 == 90, never a 400), the lower clamp and the empty list.
func TestCredentialUsageWindowAndEmpty(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID, ownerID := seedWorkspace(t, "credential-audit-window")
	owner := loadMemberRow(t, wsID, ownerID)
	publisherWS, publisherOwner := seedCredentialAuditPublisher(t, "credential-audit-window-publisher")
	agent := dbfx.Agent(t, "window-agent", testRuntimeID, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     publisherOwner,
	})
	issue := dbfx.Issue(t, "window issue", testutil.Cols{"workspace_id": wsID, "creator_id": testUserID})

	// Three ages bracket every boundary the clamp can produce: inside the
	// default (2d), inside the 30..90 band that only an explicit window reaches
	// (60d), and outside the upper clamp (100d). Completed, so several runs may
	// share one issue+agent (the partial unique index only allows one PENDING
	// task per issue/agent/thread).
	seedTaskUse := func(token string, usedAt testutil.Raw) {
		t.Helper()
		task := dbfx.Task(t, agent, auditTaskCols(testutil.Cols{
			"issue_id": issue, "originator_user_id": testUserID, "status": "completed",
		}))
		seedCredentialUse(t, task, testUserID, token, usedAt)
	}
	seedTaskUse("RECENT_TOKEN", testutil.Raw("now() - interval '2 days'"))
	seedTaskUse("MIDDLE_TOKEN", testutil.Raw("now() - interval '60 days'"))
	seedTaskUse("OLD_TOKEN", testutil.Raw("now() - interval '100 days'"))

	cases := []struct {
		days string
		want int
		why  string
	}{
		{"", 1, "缺省 30 天：只有 2 天前的行，60/100 天前都不在窗口内"},
		{"365", 2, "越界钳到 90（不是 400）：60 天前的出现，100 天前的不出现"},
		{"90", 2, "上限本身与 365 等价，同样包含 60 天前的行"},
		{"1", 0, "1 天窗口里三条都在窗口外"},
		{"abc", 1, "非整数回落到默认 30，不 400；60 天前的仍不出现"},
		{"0", 0, "<=0 钳到 1，不 400"},
	}
	for _, tc := range cases {
		rec, body := callCredentialUsage(t, wsID, owner, tc.days)
		if rec.Code != http.StatusOK {
			t.Fatalf("days=%q 应 200（钳制不 400），got %d %s", tc.days, rec.Code, rec.Body.String())
		}
		if len(body.Entries) != tc.want {
			t.Fatalf("days=%q 期望 %d 行（%s），got %d: %s",
				tc.days, tc.want, tc.why, len(body.Entries), rec.Body.String())
		}
	}

	// An empty window is an empty list, not null.
	emptyWS, emptyOwnerID := seedWorkspace(t, "credential-audit-empty")
	emptyOwner := loadMemberRow(t, emptyWS, emptyOwnerID)
	rec, body := callCredentialUsage(t, emptyWS, emptyOwner, "")
	if rec.Code != http.StatusOK || len(body.Entries) != 0 {
		t.Fatalf("无数据应 200 空列表，got %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"entries":[]`) {
		t.Fatalf("空结果应序列化为 []，got %s", rec.Body.String())
	}
	if body.Summary.Tasks != 0 || body.Summary.Members != 0 || body.Summary.Variables != 0 {
		t.Fatalf("空结果 summary 应全 0，got %+v", body.Summary)
	}
}

// TestCredentialUsageRequiresMember: without the membership middleware context
// the endpoint refuses instead of guessing a workspace.
func TestCredentialUsageRequiresMember(t *testing.T) {
	api := &sharing.API{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/sharing/credential-usage", nil)
	api.CredentialUsage(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "workspace_member_required") {
		t.Fatalf("无成员上下文应 403 workspace_member_required，got %d %s", rec.Code, rec.Body.String())
	}
}

// TestCredentialUsageDeletedMemberName: the audit row survives a deleted
// account and reports a null name (review_focus: missing display name).
func TestCredentialUsageDeletedMemberName(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID, ownerID := seedWorkspace(t, "credential-audit-deleted")
	owner := loadMemberRow(t, wsID, ownerID)
	goneID := addWorkspaceMember(t, wsID, "credential-audit-gone@multica.test", "member")
	publisherWS, publisherOwner := seedCredentialAuditPublisher(t, "credential-audit-deleted-publisher")
	agent := dbfx.Agent(t, "deleted-agent", testRuntimeID, testutil.Cols{
		"workspace_id": publisherWS,
		"owner_id":     publisherOwner,
	})
	issue := dbfx.Issue(t, "deleted member issue", testutil.Cols{"workspace_id": wsID, "creator_id": goneID})
	task := dbfx.Task(t, agent, auditTaskCols(testutil.Cols{"issue_id": issue, "originator_user_id": goneID}))
	seedCredentialUse(t, task, goneID, "GONE_TOKEN", testutil.Raw("now() - interval '1 day'"))
	if _, err := testPool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, goneID); err != nil {
		t.Fatalf("delete user: %v", err)
	}

	rec, body := callCredentialUsage(t, wsID, owner, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("deleted member case 应 200，got %d %s", rec.Code, rec.Body.String())
	}
	if len(body.Entries) != 1 {
		t.Fatalf("账号删除后审计行仍应出现，got %d: %s", len(body.Entries), rec.Body.String())
	}
	if body.Entries[0].UserName != nil {
		t.Fatalf("账号已删除时 user_name 应为 null，got %v", *body.Entries[0].UserName)
	}
}
