package agents

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestWorkspacePrivateMemoryRefresh(t *testing.T) {
	s, fx, a, id, rt := workspaceFileFixture(t)
	ctx := context.Background()
	fx.Exec(t, `UPDATE agent_runtime SET metadata=$2 WHERE id=$1`, rt, `{"capabilities":["seeyon-workspace-files-v1","seeyon-workspace-memory-import-v1"]}`)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory WHERE scope='agent' AND scope_id=$1`, id)
	fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_event WHERE workspace_id=$1`, a.WorkspaceID)
	start := func() protocol.WorkspaceFileCommand {
		t.Helper()
		var options map[string]any
		fileCall(t, s, a, "GET", "/workspace-files/options?agent_id="+id, nil, 200, &options)
		in := map[string]any{"agent_id": id, "action": "import_memory", "path": protocol.WorkspaceMemoryEntriesPath, "request_id": NewID(), "expected_binding_key": options["binding_key"]}
		var op WorkspaceFileOperation
		fileCall(t, s, a, "POST", "/workspace-files", in, 202, &op)
		cmd, e := s.ClaimWorkspaceFile(ctx, op.ID)
		if e != nil {
			t.Fatal(e)
		}
		return cmd
	}
	finish := func(cmd protocol.WorkspaceFileCommand, text string) WorkspaceFileOperation {
		t.Helper()
		r := protocol.WorkspaceFileReport{ClaimToken: cmd.ClaimToken, Import: &protocol.WorkspaceMemoryImport{Documents: []protocol.WorkspaceMemoryDocument{{Name: "lesson.md", Content: text}, {Name: "empty.md"}}}}
		for range 2 {
			if e := s.ReportWorkspaceFile(ctx, cmd.ID, r); e != nil {
				t.Fatal(e)
			}
		}
		var op WorkspaceFileOperation
		fileCall(t, s, a, "GET", "/workspace-files/"+cmd.ID, nil, 200, &op)
		return op
	}
	stale := start()
	first := finish(start(), "# Initially saved")
	if first.ImportSummary == nil || *first.ImportSummary != (memoryImportSummary{Added: 1, Skipped: 1}) {
		t.Fatalf("first: %+v", first)
	}
	if got := finish(stale, "old capture"); got.Status != "failed" || got.ErrorCode != "workspace_memory_refresh_superseded" {
		t.Fatalf("stale: %+v", got)
	}
	if got := finish(start(), "# Initially saved"); got.ImportSummary.Unchanged != 1 {
		t.Fatalf("repeat: %+v", got)
	}
	if got := finish(start(), "# Refreshed"); got.ImportSummary.Updated != 1 {
		t.Fatalf("changed: %+v", got)
	}
	var m memoryList
	fileCall(t, s, a, "GET", "/memory?agent_id="+id, nil, 200, &m)
	if len(m.Items) != 1 || m.Items[0].SourceType != "workspace" || m.Items[0].Content != "# Refreshed" || m.Items[0].Scope != "agent" {
		t.Fatalf("private library: %+v", m)
	}
	var edited Memory
	fileCall(t, s, a, "PATCH", "/memory/"+m.Items[0].ID, map[string]any{"checksum": m.Items[0].Checksum, "content": "Owner edition"}, 200, &edited)
	if got := finish(start(), "# Remote edit"); got.ImportSummary.Preserved != 1 {
		t.Fatalf("manual edit overwritten: %+v", got)
	}
	fileCall(t, s, a, "DELETE", "/memory/"+edited.ID, map[string]any{"checksum": edited.Checksum}, 200, nil)
	if got := finish(start(), "# Remote edit"); got.ImportSummary.Preserved != 1 {
		t.Fatalf("tombstone ignored: %+v", got)
	}
}

func TestWorkspaceMemoryWithSectionHeadingsKeepsFilename(t *testing.T) {
	m, err := workspaceDocumentMemory(protocol.WorkspaceMemoryDocument{Name: "runtime-recovery.md", Content: "# 目标\n- Recover the runtime.\n# 结果\nVerified."}, memoryScope{ID: NewID(), Kind: "agent"})
	if err != nil || m.Title != "runtime-recovery" || m.Summary != "Recover the runtime." {
		t.Fatalf("%+v %v", m, err)
	}
}
