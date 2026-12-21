package handler

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCommentDeliveryUsesReceivingWorkspace(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	id, runtimeID, publisher := sharedAgentFixture(t, "shared comment target")
	issueID := dbfx.Issue(t, "delivery in the receiving workspace")
	commentID := dbfx.Comment(t, issueID, "Please check the test evidence.")
	input := commentDeliveryAdmissionForTest(t, db.UpsertCommentDeliveryObligationParams{
		CommentID: parseUUID(commentID), AgentID: parseUUID(id), WorkspaceID: parseUUID(testWorkspaceID),
	})
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	assertReachable := func(want bool) {
		t.Helper()
		row, admissionErr := q.UpsertCommentDeliveryObligation(ctx, input)
		target, lockErr := q.LockAgentForCommentDelivery(ctx, db.LockAgentForCommentDeliveryParams{AgentID: input.AgentID, WorkspaceID: input.WorkspaceID})
		if !want {
			if !errors.Is(admissionErr, pgx.ErrNoRows) || !errors.Is(lockErr, pgx.ErrNoRows) {
				t.Fatalf("unshared agent accepted: admission %v, lock %v", admissionErr, lockErr)
			}
			return
		}
		if admissionErr != nil || lockErr != nil || row.WorkspaceID != input.WorkspaceID || row.IssueID != parseUUID(issueID) || target.WorkspaceID != parseUUID(publisher) {
			t.Fatalf("wrong delivery scope: admission %v, lock %v", admissionErr, lockErr)
		}
		ok, err := q.LockCommentDeliveryOwners(ctx, db.LockCommentDeliveryOwnersParams{
			AgentID: input.AgentID, WorkspaceID: input.WorkspaceID, IssueID: row.IssueID, RuntimeID: parseUUID(runtimeID),
		})
		if err != nil || !ok {
			t.Fatalf("lock shared delivery owners: %t, %v", ok, err)
		}
		if err := q.DeleteCommentDeliveryObligationsForAgent(ctx, input.AgentID); err != nil {
			t.Fatal(err)
		}
		_, err = q.GetCommentDeliveryObligation(ctx, db.GetCommentDeliveryObligationParams{AgentID: input.AgentID, CommentID: input.CommentID, WorkspaceID: input.WorkspaceID})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("cancel left a pending obligation: %v", err)
		}
	}
	assertReachable(true)
	if _, err := tx.Exec(ctx, "UPDATE agent_workspace_share SET status='rejected' WHERE agent_id=$1 AND workspace_id=$2", id, testWorkspaceID); err != nil {
		t.Fatal(err)
	}
	assertReachable(false)
	if _, err := tx.Exec(ctx, "DELETE FROM agent_workspace_share WHERE agent_id=$1 AND workspace_id=$2", id, testWorkspaceID); err != nil {
		t.Fatal(err)
	}
	assertReachable(false)
	if _, err := tx.Exec(ctx, "UPDATE agent SET is_global=true WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	assertReachable(true)
	wrong := input
	wrong.WorkspaceID = parseUUID(publisher)
	if _, err := q.UpsertCommentDeliveryObligation(ctx, wrong); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("comment admitted outside its workspace: %v", err)
	}
}
