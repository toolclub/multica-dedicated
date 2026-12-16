package handler

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgtype"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestWorkflowReferenceEventUsesNativeIssuePayloadWithoutChangingRevision(t *testing.T) {
	ctx := context.Background()
	id := dbfx.Issue(t, "Public parent snapshot")
	before, err := testHandler.Queries.GetIssue(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	h := *testHandler
	h.Bus = events.New()
	var captured []events.Event
	h.Bus.Subscribe(protocol.EventIssueUpdated, func(event events.Event) { captured = append(captured, event) })
	h.PublishWorkflowReferenceChange(ctx, parseUUID(testWorkspaceID), []pgtype.UUID{parseUUID(id)})
	if len(captured) != 1 || captured[0].WorkspaceID != testWorkspaceID {
		t.Fatalf("events=%v", captured)
	}
	raw, err := json.Marshal(captured[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) != 1 || len(payload["issue"]) == 0 {
		t.Fatalf("unexpected private reference payload: %s", raw)
	}
	var issue IssueResponse
	if err := json.Unmarshal(payload["issue"], &issue); err != nil {
		t.Fatal(err)
	}
	if issue.ID != id || issue.Title != before.Title {
		t.Fatalf("incomplete native Issue payload: %s", raw)
	}
	after, err := h.Queries.GetIssue(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != before.Revision || after.Status != before.Status {
		t.Fatal("reference event changed the Issue")
	}
}
