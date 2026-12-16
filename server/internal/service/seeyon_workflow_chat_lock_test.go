package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/workflows"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSeeyonWorkflowDirectChatFencesWorkspaceBeforeSessionLock(t *testing.T) {
	f, _ := newPrincipalFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, user := parseTestUUID(t, f.WorkspaceID), parseTestUUID(t, f.UserID)
	project := f.Project(t, "Chat workflow project")
	runtime := f.Runtime(t, "Chat workflow runtime")
	agentID := f.Agent(t, "Chat workflow Mika", runtime)
	chatID := f.ChatSession(t, agentID)
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "work", Title: "Work", Description: "Deliver the goal", Assignee: &workflows.Assignee{Type: "member", ID: f.UserID}}}, Edges: []workflows.Edge{}}
	raw, _ := json.Marshal(graph)
	docID := f.Insert(t, "seeyon_workflow_document", testutil.Cols{"workspace_id": f.WorkspaceID, "kind": "reference", "owner_id": f.UserID, "name": "Chat workflow", "graph": raw, "chat_session_id": chatID, "project_id": project, "active_revision": 1})
	if e := f.q.SeeyonSetWorkflowEnabled(ctx, db.SeeyonSetWorkflowEnabledParams{WorkspaceID: ws, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	if _, e := f.q.SeeyonCreateWorkflowRevision(ctx, db.SeeyonCreateWorkflowRevisionParams{DocumentID: parseTestUUID(t, docID), Revision: 1, Name: "Chat workflow", Graph: raw, Text: "Applied plan", CreatedBy: user}); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		_, _ = f.Pool.Exec(context.Background(), "DELETE FROM seeyon_workflow_revision WHERE document_id=$1", docID)
		_, _ = f.Pool.Exec(context.Background(), "DELETE FROM seeyon_workflow_config WHERE workspace_id=$1", f.WorkspaceID)
	})
	session, e := f.q.GetChatSession(ctx, parseTestUUID(t, chatID))
	if e != nil {
		t.Fatal(e)
	}
	agent, e := f.q.GetAgent(ctx, parseTestUUID(t, agentID))
	if e != nil {
		t.Fatal(e)
	}
	deletion, e := f.Pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer deletion.Rollback(context.Background())
	q := f.q.WithTx(deletion)
	if _, e = q.LockWorkspaceForDelete(ctx, ws); e != nil {
		t.Fatal(e)
	}
	var pid int32
	if e = deletion.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); e != nil {
		t.Fatal(e)
	}
	sent := make(chan error, 1)
	selected := workflows.WithSelection(ctx, docID, 1, f.UserID)
	go func() {
		_, err := f.svc.TaskSvc.SendDirectChatMessage(selected, session, agent, user, "Please discuss this workflow", nil, "member", user)
		sent <- err
	}()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if e = f.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity a WHERE $1::integer=ANY(pg_blocking_pids(a.pid)))", pid).Scan(&waiting); e != nil {
			t.Fatal(e)
		}
		if waiting {
			break
		}
		select {
		case err := <-sent:
			t.Fatalf("send bypassed workspace fence: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	// Before the Seeyon pre-lock, send owned this session while waiting on the
	// workspace; deletion then waited on the session and formed a deadlock.
	if _, e = q.LockChatSessionsByWorkspace(ctx, ws); e != nil {
		t.Fatalf("chat/workspace lock cycle: %v", e)
	}
	if e = workflows.DeleteWorkspace(ctx, q, ws); e != nil {
		t.Fatal(e)
	}
	if e = q.DeleteWorkspace(ctx, ws); e != nil {
		t.Fatal(e)
	}
	if e = deletion.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-sent:
		if e == nil {
			t.Fatal("chat send committed after workspace deletion")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var tasks, messages int
	if e = f.Pool.QueryRow(ctx, "SELECT count(*) FROM agent_task_queue WHERE workspace_id=$1", ws).Scan(&tasks); e != nil {
		t.Fatal(e)
	}
	if e = f.Pool.QueryRow(ctx, "SELECT count(*) FROM chat_message WHERE chat_session_id=$1", chatID).Scan(&messages); e != nil {
		t.Fatal(e)
	}
	if tasks != 0 || messages != 0 {
		t.Fatalf("send left orphaned data: tasks=%d messages=%d", tasks, messages)
	}
}
