package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// quickCreateContextJSON builds the typed context a quick-create task carries.
func quickCreateContextJSON(workspaceID, prompt string) testutil.Raw {
	payload, err := json.Marshal(service.QuickCreateContext{
		Type:        service.QuickCreateContextType,
		Prompt:      prompt,
		RequesterID: testUserID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		panic(err)
	}
	return testutil.Raw("$json$" + string(payload) + "$json$::jsonb")
}

// sharedAgentFixture seeds a second workspace with a runtime and an agent that
// runs there, mirroring a shared agent: the agent row belongs to the publisher
// while its runs happen in the receiving workspace.
func sharedAgentFixture(t *testing.T, name string) (agentID, runtimeID, publisherWorkspaceID string) {
	t.Helper()
	publisherWorkspaceID = dbfx.Insert(t, "workspace", testutil.Cols{
		"name": "Shared publisher",
		"slug": fmt.Sprintf("shared-pub-%d", time.Now().UnixNano()),
	})
	runtimeID = dbfx.Runtime(t, name+" runtime", testutil.Cols{"workspace_id": publisherWorkspaceID})
	agentID = dbfx.Agent(t, name, runtimeID, testutil.Cols{"workspace_id": publisherWorkspaceID})
	// The receiver reaches the agent through a live share; without it the list
	// endpoint 404s before any of the scoping under test runs.
	dbfx.Insert(t, "agent_workspace_share", testutil.Cols{
		"agent_id":     agentID,
		"workspace_id": testWorkspaceID,
		"created_by":   testUserID,
		"status":       "active",
	})
	return agentID, runtimeID, publisherWorkspaceID
}

// A quick-create origin lookup must prove tenancy from the run, not from the
// agent's home workspace: shared agents keep their own workspace while running
// in the receiver's, and joining agent made every "assign work" run fail its
// follow-up issue creation with a 500.
func TestCreateIssue_QuickCreateOriginAcceptsSharedAgent(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID, runtimeID, _ := sharedAgentFixture(t, "shared quick-create agent")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"status":              "running",
		"context":             quickCreateContextJSON(testWorkspaceID, "创建用例"),
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})

	w := httptest.NewRecorder()
	req := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title":       "issue from shared agent quick create",
		"origin_type": "quick_create",
		"origin_id":   taskID,
	})
	// The task-token path stamps X-Actor-Source server-side; setting it here
	// stands in for that middleware so the request acts as the shared agent.
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", agentID)
	req.Header.Set("X-Task-ID", taskID)
	testHandler.CreateIssue(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateIssue: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var created IssueResponse
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode issue: %v", err)
	}
	t.Cleanup(func() {
		cleanup := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+created.ID, nil), "id", created.ID)
		testHandler.DeleteIssue(httptest.NewRecorder(), cleanup)
	})
	var originID string
	if err := testPool.QueryRow(context.Background(),
		`SELECT COALESCE(origin_id::text, '') FROM issue WHERE id = $1`, created.ID,
	).Scan(&originID); err != nil {
		t.Fatalf("load issue origin: %v", err)
	}
	if originID != taskID {
		t.Fatalf("origin_id = %q, want the quick-create task %q", originID, taskID)
	}
}

// The activity row must be able to name and open the work a running
// quick-create run is producing: the title hint comes from the submitted
// prompt, and the produced issue is resolved from its origin before the
// completion-time link exists.
func TestListAgentTasksShowsCreatedIssueForRunningQuickCreate(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID, runtimeID, _ := sharedAgentFixture(t, "shared running agent")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"status":              "running",
		"context":             quickCreateContextJSON(testWorkspaceID, "创建用例\n\n!file[PRD.md](/api/attachments/abc/download)"),
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})
	issueID := dbfx.Issue(t, "创建用例", testutil.Cols{
		"origin_type": "quick_create",
		"origin_id":   taskID,
	})
	var number int32
	var prefix string
	if err := testPool.QueryRow(context.Background(),
		`SELECT i.number, w.issue_prefix FROM issue i JOIN workspace w ON w.id = i.workspace_id WHERE i.id = $1`, issueID,
	).Scan(&number, &prefix); err != nil {
		t.Fatalf("load issue number: %v", err)
	}

	req := withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks", nil), "id", agentID)
	var tasks []AgentTaskResponse
	testutil.Call(t, testHandler.ListAgentTasks, req).Want(http.StatusOK).JSON(&tasks)
	if len(tasks) != 1 || tasks[0].ID != taskID {
		t.Fatalf("tasks = %+v, want exactly the running quick-create task", tasks)
	}
	row := tasks[0]
	if row.TitleHint != "创建用例" {
		t.Fatalf("title_hint = %q, want the first prompt line with attachment markup stripped", row.TitleHint)
	}
	if row.CreatedIssue == nil {
		t.Fatal("created_issue is nil; a running quick-create row cannot jump to its issue")
	}
	if row.CreatedIssue.ID != issueID || row.CreatedIssue.Title != "创建用例" {
		t.Fatalf("created_issue = %+v, want %s / 创建用例", row.CreatedIssue, issueID)
	}
	if want := fmt.Sprintf("%s-%d", prefix, number); row.CreatedIssue.Identifier != want {
		t.Fatalf("created_issue.identifier = %q, want %q", row.CreatedIssue.Identifier, want)
	}
}

// Work belongs to the workspace it ran in: the receiver's history shows its own
// run and never the publisher-workspace row, regardless of where the agent lives.
func TestListAgentTasksScopesRunsToCallerWorkspace(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID, runtimeID, publisherWorkspaceID := sharedAgentFixture(t, "shared scoped agent")
	receiverTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"status":              "running",
		"context":             quickCreateContextJSON(testWorkspaceID, "receiver work"),
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})
	publisherTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"status":              "running",
		"workspace_id":        publisherWorkspaceID,
		"context":             quickCreateContextJSON(publisherWorkspaceID, "publisher work"),
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})

	req := withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks", nil), "id", agentID)
	var tasks []AgentTaskResponse
	testutil.Call(t, testHandler.ListAgentTasks, req).Want(http.StatusOK).JSON(&tasks)
	if len(tasks) != 1 || tasks[0].ID != receiverTaskID {
		t.Fatalf("tasks = %+v, want only the receiver-workspace run %s", tasks, receiverTaskID)
	}
	for _, task := range tasks {
		if task.ID == publisherTaskID {
			t.Fatal("publisher-workspace run leaked into the receiver's history")
		}
	}
}

func TestQuickCreateTitleHint(t *testing.T) {
	build := func(kind, prompt string) db.AgentTaskQueue {
		payload, err := json.Marshal(map[string]string{"type": kind, "prompt": prompt})
		if err != nil {
			t.Fatalf("marshal context: %v", err)
		}
		return db.AgentTaskQueue{Context: payload}
	}
	cases := []struct {
		name   string
		task   db.AgentTaskQueue
		expect string
	}{
		{"first non-empty line", build("quick_create", "\n\n创建用例\n第二行"), "创建用例"},
		{"attachment markup stripped", build("quick_create", "生成用例\n!file[a.md](/api/attachments/1/download)"), "生成用例"},
		{"markup-only prompt", build("quick_create", " !file[a.md](/x) \n正文"), "正文"},
		{"long line truncated", build("quick_create", strings.Repeat("测", 200)), strings.Repeat("测", 120)},
		{"other kinds", build("chat", "hello"), ""},
		{"no context", db.AgentTaskQueue{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := quickCreateTitleHint(tc.task); got != tc.expect {
				t.Fatalf("quickCreateTitleHint = %q, want %q", got, tc.expect)
			}
		})
	}
}
