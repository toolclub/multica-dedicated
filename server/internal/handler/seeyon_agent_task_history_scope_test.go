// 跨区运行历史的"不回流"用例（复审 r2 P1）：接收方成员可以看共享智能体，
// 但只能看上下文属于接收方工作区的运行；发布方自用运行的 issue id 与
// trigger_summary 不得出现在响应里。把 handler 里的 context_workspace_id
// 去掉（或 SQL 过滤去掉）时本用例变红。 by AI.Coding
package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func withWorkspaceMemberContextFor(t *testing.T, req *http.Request, workspaceID, userID string) *http.Request {
	t.Helper()
	memberRow, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      parseUUID(userID),
		WorkspaceID: parseUUID(workspaceID),
	})
	if err != nil {
		t.Fatalf("load member row for user %s in %s: %v", userID, workspaceID, err)
	}
	req.Header.Set("X-User-ID", userID)
	req.Header.Set("X-Workspace-ID", workspaceID)
	return req.WithContext(middleware.SetMemberContext(req.Context(), workspaceID, memberRow))
}

func TestListAgentTasksScopesSharedAgentHistoryToCallerWorkspace(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	pubWS, pubOwner := seedWorkspace(t, "history-pub")
	recvWS, _ := seedWorkspace(t, "history-recv")
	runtimeID := dbfx.Runtime(t, "history runtime", testutil.Cols{
		"workspace_id": pubWS,
		"owner_id":     pubOwner,
	})
	agentID := dbfx.Agent(t, "history shared agent", runtimeID, testutil.Cols{
		"workspace_id":    pubWS,
		"owner_id":        pubOwner,
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	dbfx.InsertNoID(t, "agent_workspace_share", testutil.Cols{
		"agent_id": agentID, "workspace_id": recvWS, "created_by": testUserID, "status": "active",
	}, "agent_id = $1 AND workspace_id = $2", agentID, recvWS)

	pubIssue := dbfx.Issue(t, "publisher self-use run", testutil.Cols{"workspace_id": pubWS})
	recvIssue := dbfx.Issue(t, "receiving workspace run", testutil.Cols{"workspace_id": recvWS})
	pubTask := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":      runtimeID,
		"issue_id":        pubIssue,
		"trigger_summary": "PUBLISHER-SECRET-SUMMARY",
	})
	recvTask := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":      runtimeID,
		"issue_id":        recvIssue,
		"trigger_summary": "receiving workspace context",
	})

	list := func(workspaceID, userID string) (int, string, []AgentTaskResponse) {
		t.Helper()
		req := newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks", nil)
		req = withURLParam(req, "id", agentID)
		req = withWorkspaceMemberContextFor(t, req, workspaceID, userID)
		rec := httptest.NewRecorder()
		testHandler.ListAgentTasks(rec, req)
		var tasks []AgentTaskResponse
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &tasks); err != nil {
				t.Fatalf("decode tasks: %v (body=%s)", err, rec.Body.String())
			}
		}
		return rec.Code, rec.Body.String(), tasks
	}

	// Receiver member: only the run whose issue belongs to the receiving
	// workspace. The publisher's issue id and summary must not cross the share.
	code, body, tasks := list(recvWS, testUserID)
	if code != http.StatusOK {
		t.Fatalf("receiver list: %d %s", code, body)
	}
	if len(tasks) != 1 || tasks[0].ID != recvTask {
		t.Fatalf("receiver tasks = %+v, want exactly %s", tasks, recvTask)
	}
	if strings.Contains(body, "PUBLISHER-SECRET-SUMMARY") || strings.Contains(body, pubIssue) {
		t.Fatalf("publisher-side run leaked to the receiver: %s", body)
	}
	if tasks[0].IssueID != recvIssue {
		t.Fatalf("receiver task issue = %s, want %s", tasks[0].IssueID, recvIssue)
	}

	// Publisher member (the agent's own workspace): only its own run. Work
	// belongs to the workspace it ran in, so a receiver-workspace run must not
	// flow back either.
	code, body, tasks = list(pubWS, pubOwner)
	if code != http.StatusOK {
		t.Fatalf("publisher list: %d %s", code, body)
	}
	ids := map[string]bool{}
	for _, task := range tasks {
		ids[task.ID] = true
	}
	if len(tasks) != 1 || !ids[pubTask] {
		t.Fatalf("publisher tasks = %+v, want only %s", tasks, pubTask)
	}
	if ids[recvTask] {
		t.Fatalf("receiver-workspace run leaked into the publisher's history: %+v", tasks)
	}
	if !strings.Contains(body, "PUBLISHER-SECRET-SUMMARY") {
		t.Fatal("publisher view must keep its own trigger summary")
	}
}
