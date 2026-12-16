package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestPrivateUploadActivatesAll120Entries(t *testing.T) {
	f, _ := newMemoryUploadDBFixture(t)
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	ctx := context.Background()
	var archive []uploadFixture
	var findings []protocol.MemoryExtractionCandidate
	for _, path := range []string{"agent/first.md", "agent/next.md"} {
		var body strings.Builder
		for i := 0; i < 60; i++ {
			line := fmt.Sprintf("For problem %03d of %s, verify the configured receipt before proceeding.", i, path)
			body.WriteString(line + "\n")
			findings = append(findings, protocol.MemoryExtractionCandidate{Reviewed: true, SourcePath: path, Evidence: line, Title: fmt.Sprintf("%s %d", path, i), Content: line, Summary: "When validating this receipt"})
		}
		archive = append(archive, uploadFixture{path, body.String()})
	}
	input := uploadInput{agent: f.agent, request: NewID(), filename: "large.zip", raw: uploadZIP(t, archive)}
	jobs, err := f.h.Store.enqueueUpload(ctx, f.a, input)
	if err != nil {
		t.Fatal(err)
	}
	job := jobs[0].ID
	cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job, true)
	if err != nil || cmd.ArchiveResultLimit != agentmemory.MaxPrivateLibraryEntries {
		t.Fatalf("server result budget: %v, %v", cmd, err)
	}
	report := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, ArchiveCoverage: testReviewed(t, cmd), Candidates: findings}
	for i := 0; i < 2; i++ {
		if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job, report, true); err != nil {
			t.Fatal(err)
		}
	}
	input.request = NewID()
	replayed, err := f.h.Store.enqueueUpload(ctx, f.a, input)
	if err != nil || replayed[0].ID != job || len(replayed[0].ResultIds) != 120 || replayed[0].Status != "completed" {
		t.Fatalf("invalid replay: %s %d %v", replayed[0].Status, len(replayed[0].ResultIds), err)
	}
	var counts uploadDeltaCounts
	if err = json.Unmarshal(replayed[0].DeltaCounts, &counts); err != nil || counts.Inserted != 120 || counts.PendingActivation != 0 {
		t.Fatal(counts, err)
	}
	all := f.memories(t)
	if len(all) != 120 {
		t.Fatal("catalog", len(all))
	}
	perSource := map[string]int{}
	for _, m := range all {
		if m.Status != "active" {
			t.Fatal(m.Status)
		}
		perSource[m.SourcePath]++
	}
	if perSource[archive[0].name] != 60 || perSource[archive[1].name] != 60 {
		t.Fatal(perSource)
	}
	task := f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "originator_user_id": f.a.UserID, "accountable_user_id": f.a.UserID})
	f.fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, f.a.WorkspaceID)
	bundle, err := f.h.Store.MemoryDelivery(ctx, f.a.WorkspaceID, f.agent, f.a.UserID, f.a.UserID, task, "", "chat", "", "", false)
	if err != nil || len(bundle.Entries) != 120 {
		t.Fatalf("delivery: %v, %v", bundle, err)
	}
}

func TestPrivateLibraryHardLimitsIncludePending(t *testing.T) {
	rows := make([]Memory, agentmemory.MaxPrivateLibraryEntries)
	for i := range rows {
		rows[i] = Memory{Scope: "agent", Status: "pending", Title: "A", Content: "B"}
	}
	if err := checkPrivateLibraryBudget(rows); err != nil {
		t.Fatal(err)
	}
	if e := checkPrivateLibraryBudget(append(rows, rows[0])); e == nil || e.(*APIError).Code != "memory_library_limit_exceeded" {
		t.Fatal(e)
	}
	large := strings.Repeat("x", agentmemory.MaxContentBytes)
	for i := range rows {
		rows[i].Content = large
	}
	if e := checkPrivateLibraryBudget(rows); e == nil || e.(*APIError).Code != "memory_storage_budget_exceeded" {
		t.Fatal(e)
	}
}

func TestPrivateUploadRevisionKeepsPriorPendingStatus(t *testing.T) {
	f := mergeFixture(t)
	var manual Memory
	for i := 0; i <= 100; i++ {
		fileCall(t, f.service, f.a, "POST", "/memory", memoryInput{AgentID: f.agent, Kind: "experience", Title: fmt.Sprintf("manual %d", i), Content: "An owner's independent note."}, 201, &manual)
	}
	old := "The receiving cutoff is strictly above 31 grams after the custodian signs."
	next := strings.Replace(old, "31", "35", 1)
	j := f.revision(t, "# Spring returns\n## Receiving\n"+old, rule(old))
	m := f.entries(t)[old]
	if j.Status != "completed" || m.Status != "active" {
		t.Fatal(j.Status, m.Status)
	}
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum, "status": "pending"}, 200, nil)
	j = f.revision(t, "# Spring returns\n## Receiving\n"+next, rule(next))
	updated := f.entries(t)[next]
	if j.Status != "completed" || updated.ID != m.ID || updated.Status != "pending" {
		t.Fatal("revision replaced or activated the pending entry", j.Status, updated.Status)
	}
}
