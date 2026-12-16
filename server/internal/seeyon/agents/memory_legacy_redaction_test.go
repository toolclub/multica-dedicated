package agents

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestLegacyClientCannotResumeRedactedPrivateContext(t *testing.T) {
	f := newExtractFixture(t)
	ctx := context.Background()
	store := f.h.Store
	service := &Service{Store: store, Host: f.h}
	f.fx.Cleanup(t, "DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1", f.a.WorkspaceID)
	var memory Memory
	fileCall(t, service, f.a, "POST", "/memory", memoryInput{AgentID: f.agent, Kind: "rule", Title: "Owner rule", Content: "Use the owner's release checklist."}, 201, &memory)
	task := f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "originator_user_id": f.a.UserID, "accountable_user_id": f.a.UserID, "session_id": "owner-session", "work_dir": "/owner-workdir"})
	private, err := store.MemoryDelivery(ctx, f.a.WorkspaceID, f.agent, f.a.UserID, f.a.UserID, task, "", "issue", "", "", false)
	if err != nil || !private.HasPrivateEntries() {
		t.Fatalf("initial private capture: %v", err)
	}
	// A retry on a newly untrusted runtime strips the stored content; the
	// previous native session and working directory still saw the original.
	public, err := store.MemoryDelivery(ctx, f.a.WorkspaceID, f.agent, f.a.UserID, "", task, "", "issue", "", "", false)
	if err != nil || public == nil || len(public.Entries) != 0 {
		t.Fatalf("redaction did not yield an empty projection: %v", err)
	}
	fileCall(t, service, f.a, "PATCH", "/memory/"+memory.ID, map[string]string{"checksum": memory.Checksum, "status": "disabled"}, 200, nil)
	for _, tc := range []struct {
		name  string
		claim LegacyMemoryClaim
		want  bool
	}{
		{"cold", LegacyMemoryClaim{IncludePrivate: true}, false},
		{"same task retry", LegacyMemoryClaim{IncludePrivate: true, TaskID: task}, true},
		{"untrusted retry on a clean machine", LegacyMemoryClaim{TaskID: task}, false},
		{"native session", LegacyMemoryClaim{IncludePrivate: true, PriorSession: "owner-session"}, true},
		{"working directory", LegacyMemoryClaim{IncludePrivate: true, PriorWorkdir: "/owner-workdir"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			required, err := store.MemoryRuntimeRequired(ctx, f.a.WorkspaceID, f.agent, tc.claim)
			if err != nil || required != tc.want {
				t.Fatalf("upgrade required=%v want=%v, error=%v", required, tc.want, err)
			}
		})
	}
}
