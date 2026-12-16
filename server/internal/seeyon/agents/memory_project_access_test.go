package agents

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestMemoryProjectRevocationHidesHistoryEditsAndSync(t *testing.T) {
	s, fx, a, agent, _ := workspaceFileFixture(t)
	project := fx.Project(t, "Visible at creation")
	fx.Cleanup(t, "DELETE FROM seeyon_agent_memory WHERE workspace_id=$1", a.WorkspaceID)
	fx.Cleanup(t, "DELETE FROM seeyon_agent_memory_event WHERE workspace_id=$1", a.WorkspaceID)
	makeInput := func(title, projectID string) memoryInput {
		return memoryInput{Kind: "experience", AgentID: agent, RequestID: NewID(), Title: title, Content: "Handle the release.", ProjectID: projectID}
	}
	original := makeInput("Private project", project)
	var private, public Memory
	fileCall(t, s, a, "POST", "/memory", original, 201, &private)
	fileCall(t, s, a, "POST", "/memory", makeInput("Public", ""), 201, &public)
	check := func(count int) {
		t.Helper()
		var entries memoryList
		fileCall(t, s, a, "GET", "/memory?agent_id="+agent, nil, 200, &entries)
		var events struct{ Items []memoryEvent }
		fileCall(t, s, a, "GET", "/memory/events?agent_id="+agent, nil, 200, &events)
		if len(events.Items) != count || len(entries.Items) != count {
			t.Fatalf("memory count %d, history count %d, want %d", len(entries.Items), len(events.Items), count)
		}
		if count == 1 && (events.Items[0].MemoryID != public.ID || entries.Items[0].ID != public.ID) {
			t.Fatal("memory list or audit exposed private entry")
		}
		ctx := context.Background()
		bundle, digest, err := s.libraryMemory(ctx, a, agent, NewID(), "/work/private", false)
		if err != nil || len(bundle.Entries) != count {
			t.Fatalf("portable memory count, want %d: %v", count, err)
		}
		_, desired, err := s.libraryMemory(ctx, a, agent, NewID(), "/work/private", true)
		if err != nil || digest != desired {
			t.Fatalf("sync fingerprint disagrees with visible entries: %v", err)
		}
	}
	check(2)
	fx.Exec(t, "UPDATE project SET visibility='private' WHERE id=$1", project)
	check(1)
	fileCall(t, s, a, "POST", "/memory", original, 404, nil)
	fileCall(t, s, a, "POST", "/memory", makeInput("Blocked", project), 400, nil)
	fileCall(t, s, a, "PATCH", "/memory/"+private.ID, map[string]any{"checksum": private.Checksum, "project_id": ""}, 404, nil)
	fileCall(t, s, a, "DELETE", "/memory/"+private.ID, map[string]any{"checksum": private.Checksum}, 404, nil)
	fileCall(t, s, a, "PATCH", "/memory/"+public.ID, map[string]any{"checksum": public.Checksum, "project_id": project}, 400, nil)
	fx.InsertNoID(t, "project_member", testutil.Cols{"workspace_id": a.WorkspaceID, "project_id": project, "user_id": a.UserID}, "project_id=$1 AND user_id=$2", project, a.UserID)
	check(2)
	fileCall(t, s, a, "POST", "/memory", original, 201, nil)
}
