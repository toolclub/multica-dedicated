package workflows

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestParentCoordinatorUsesSnapshotTaskAgent(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	f.request(t, "PATCH", "/config", map[string]any{"enabled": true}, 200)
	runtime := f.Runtime(t, "Coordinator runtime")
	agent := f.Agent(t, "Mika", runtime)
	chat := f.ChatSession(t, agent)
	ref := f.request(t, "POST", "/references", map[string]any{"name": "Coordinator plan", "graph": f.graph(), "chat_session_id": chat}, 201)
	refID := ref["id"].(string)
	ref = f.request(t, "POST", "/references/"+refID+"/apply", map[string]any{"version": version(ref)}, 200)
	task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "chat_session_id": chat, "originator_user_id": f.user, "accountable_user_id": f.user, "initiator_user_id": f.user})
	if err := Capture(WithSelection(ctx, refID, int32(ref["active_revision"].(float64)), f.user), f.q, uid(f.ws), uid(f.user), uid(chat), pgtype.UUID{}, uid(task)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		kind   pgtype.Text
		id     pgtype.UUID
		reject bool
	}{
		{name: "omitted"}, {name: "same agent", kind: pgtype.Text{String: "agent", Valid: true}, id: uid(agent)},
		{name: "different member", kind: pgtype.Text{String: "member", Valid: true}, id: uid(f.user), reject: true},
		{name: "different agent", kind: pgtype.Text{String: "agent", Valid: true}, id: uid(f.Agent(t, "Other", runtime)), reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind, id, err := ParentCoordinator(ctx, f.q, uid(f.ws), pgtype.UUID{}, uid(task), uid(agent), tc.kind, tc.id)
			if tc.reject {
				if err == nil {
					t.Fatal("accepted different coordinator")
				}
				return
			}
			if err != nil || kind.String != "agent" || id != uid(agent) {
				t.Fatalf("coordinator = %v %v, %v", kind, id, err)
			}
		})
	}
	// Internal service callers must not fill assignment after admission gates.
	parentID := f.Issue(t, "Parent")
	issue, err := f.q.GetIssue(ctx, uid(parentID))
	if err != nil {
		t.Fatal(err)
	}
	issue.CreatorType = "agent"
	issue.CreatorID = uid(agent)
	if _, err = guardCreatedParentCoordinator(ctx, f.q, issue, uid(task)); err == nil {
		t.Fatal("unassigned service create bypassed coordinator admission")
	}
	issue.AssigneeType = pgtype.Text{String: "agent", Valid: true}
	issue.AssigneeID = uid(agent)
	if _, err = guardCreatedParentCoordinator(ctx, f.q, issue, uid(task)); err != nil {
		t.Fatal(err)
	}
	// A reference already attached to an Issue never reassigns another Issue.
	if _, err = f.q.SeeyonGetWorkflow(ctx, db.SeeyonGetWorkflowParams{ID: uid(refID), WorkspaceID: uid(f.ws)}); err != nil {
		t.Fatal(err)
	}
	f.Exec(t, "UPDATE seeyon_workflow_document SET issue_id=$1 WHERE id=$2", parentID, refID)
	kind, id, err := ParentCoordinator(ctx, f.q, uid(f.ws), pgtype.UUID{}, uid(task), uid(agent), pgtype.Text{}, pgtype.UUID{})
	if err != nil || kind.Valid || id.Valid {
		t.Fatalf("already bound plan changed assignment: %v %v %v", kind, id, err)
	}
}

func TestParentCoordinatorLeavesOrdinaryCreatesUnchanged(t *testing.T) {
	f := setupAPI(t)
	ctx := context.Background()
	runtime := f.Runtime(t, "Ordinary runtime")
	agent := f.Agent(t, "Ordinary agent", runtime)
	task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "originator_user_id": f.user, "accountable_user_id": f.user})
	for _, source := range []pgtype.UUID{{}, uid(task)} {
		kind, id, err := ParentCoordinator(ctx, f.q, uid(f.ws), pgtype.UUID{}, source, uid(agent), pgtype.Text{}, pgtype.UUID{})
		if err != nil || kind.Valid || id.Valid {
			t.Fatalf("ordinary create changed: %v %v %v", kind, id, err)
		}
	}
}
