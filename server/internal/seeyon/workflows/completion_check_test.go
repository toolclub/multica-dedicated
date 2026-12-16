package workflows

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCompletionCheckOnlyHumanMikaManagedConversations(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	mika := f.Agent(t, "Mika", str(f.runtime), testutil.Cols{"system_key": "mika"})
	for _, tc := range []struct {
		name, agent string
		human       bool
		want        bool
	}{
		{"human-mika", mika, true, true}, {"automatic-mika", mika, false, false}, {"ordinary-worker", str(f.agent), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := f.Task(t, tc.agent, testutil.Cols{"runtime_id": str(f.runtime), "issue_id": str(f.issue), "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
			if err := f.q.SeeyonBindSupplementalWorkflowRun(ctx, db.SeeyonBindSupplementalWorkflowRunParams{TaskID: uid(id), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
				t.Fatal(err)
			}
			task, err := f.q.GetAgentTask(ctx, uid(id))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = TaskContext(ctx, f.q, task); err != nil {
				t.Fatal(err)
			}
			got, err := CompletionCheckReference(ctx, f.q, task, tc.human)
			if err != nil || (got == str(f.document)) != tc.want {
				t.Fatalf("reference=%q want=%t err=%v", got, tc.want, err)
			}
		})
	}
}

func TestCompletionCheckIncludesChatInputBatchOwner(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	mika := f.Agent(t, "Mika", str(f.runtime), testutil.Cols{"system_key": "mika"})
	chat := f.ChatSession(t, mika)
	f.Exec(t, "UPDATE seeyon_workflow_document SET chat_session_id=$2 WHERE id=$1", f.document, chat)
	id := f.Task(t, mika, testutil.Cols{"runtime_id": str(f.runtime), "issue_id": nil, "chat_session_id": chat, "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user})
	f.Exec(t, "UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1", id)
	task, err := f.q.GetAgentTask(ctx, uid(id))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = TaskContext(ctx, f.q, task); err != nil {
		t.Fatal(err)
	}
	got, err := CompletionCheckReference(ctx, f.q, task, false)
	if err != nil || got != str(f.document) {
		t.Fatalf("direct chat not checked: %q %v", got, err)
	}
}
