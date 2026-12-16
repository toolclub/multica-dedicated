package agents

import (
	"context"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestPrivateMemoryOwnerSurvivesAgentTransferAcrossSources(t *testing.T) {
	f := newExtractFixture(t)
	s := &Service{Store: f.h.Store, Host: f.h}
	ctx := context.Background()
	q := db.New(f.h.Store.Pool)
	create := func(actor Actor, name string) Memory {
		t.Helper()
		var m Memory
		fileCall(t, s, actor, "POST", "/memory", memoryInput{AgentID: f.agent, Kind: "experience", Title: name, Content: "Private source material for " + name}, 201, &m)
		return m
	}
	var before []Memory
	for _, source := range []string{"manual", "workspace", "auto_extracted", "upload"} {
		m := create(f.a, source)
		f.fx.Exec(t, "UPDATE seeyon_agent_memory SET data=jsonb_set(data,'{source_type}',to_jsonb($2::text)) WHERE id=$1", m.ID, source)
		before = append(before, m)
	}
	// Older editor rows already record updated_by. Missing modern source
	// metadata must not prevent their original owner from using them.
	f.fx.Exec(t, "UPDATE seeyon_agent_memory SET data=data-'source_type' WHERE id=$1", before[0].ID)
	if n := len(f.memories(t)); n != len(before) {
		t.Fatalf("original owner sees %d of %d entries", n, len(before))
	}
	otherID := f.fx.User(t, "New owner", "next-"+NewID()+"@example.test")
	f.fx.Member(t, f.a.WorkspaceID, otherID, "member")
	next := Actor{WorkspaceID: f.a.WorkspaceID, UserID: otherID, Human: true}
	f.fx.Exec(t, "UPDATE agent SET owner_id=$2 WHERE id=$1", f.agent, otherID)
	checkState := func(want int) {
		t.Helper()
		var list memoryList
		fileCall(t, s, next, "GET", "/memory?agent_id="+f.agent, nil, 200, &list)
		if len(list.Items) != want {
			t.Fatalf("private list size %d want %d", len(list.Items), want)
		}
		meta, err := q.SeeyonMemorySyncFingerprints(ctx, db.SeeyonMemorySyncFingerprintsParams{WorkspaceID: f.a.WorkspaceID, AgentID: f.agent, OwnerID: otherID, RelativeProject: relativeProject.String()})
		if err != nil || len(meta) != want {
			t.Fatalf("sync fingerprints %d want %d: %v", len(meta), want, err)
		}
		legacy, err := q.SeeyonLegacyMemoryClaim(ctx, db.SeeyonLegacyMemoryClaimParams{WorkspaceID: f.a.WorkspaceID, AgentID: f.agent, IncludePrivate: true, RelativeProject: relativeProject.String()})
		if err != nil || legacy.PrivateRequired != (want > 0) {
			t.Fatalf("legacy private requirement %v, want %d entries: %v", legacy.PrivateRequired, want, err)
		}
	}
	checkState(0)
	for _, m := range before {
		fileCall(t, s, next, "PATCH", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum, "title": "other owner"}, 404, nil)
		fileCall(t, s, next, "DELETE", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum}, 404, nil)
	}
	created := create(next, "New owner's title")
	checkState(1)
	// A request authorized just before transfer can reach the events query
	// after the new owner has started writing. Bind the query to its caller.
	events, err := q.SeeyonMemoryListEvents(ctx, db.SeeyonMemoryListEventsParams{WorkspaceID: f.a.WorkspaceID, Scope: "agent", ScopeID: f.agent, ViewerID: f.a.UserID, Owner: true})
	if err != nil || len(events) != 0 {
		t.Fatalf("previous owner received %d event titles after ownership changed: %v", len(events), err)
	}
	var result struct{ Items []memoryEvent }
	fileCall(t, s, next, "GET", "/memory/events?agent_id="+f.agent, nil, 200, &result)
	if len(result.Items) != 1 || result.Items[0].MemoryID != created.ID {
		t.Fatalf("unexpected private audit events: %d", len(result.Items))
	}
}

func TestUploadClaimCannotCrossTransferBeforeCompletion(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	job := submitUpload(t, s, f.a, f.agent, NewID(), firstFinding, 202)[0]
	cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, false)
	if err != nil || cmd.Source != firstFinding {
		t.Fatal("original owner could not claim source", err)
	}
	nextID := f.fx.User(t, "New owner", "next-"+NewID()+"@example.test")
	f.fx.Member(t, f.a.WorkspaceID, nextID, "member")
	f.fx.Exec(t, "UPDATE agent SET owner_id=$2 WHERE id=$1", f.agent, nextID)
	f.fx.Exec(t, "UPDATE agent_runtime SET owner_id=$2 WHERE id=$1", f.rt, nextID)
	report := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{uploadCandidate(firstFinding)}}
	for _, id := range []string{f.a.UserID, nextID} {
		ids, err := f.h.Store.UploadExtractionPending(ctx, f.a.WorkspaceID, id, f.rt, f.daemon, false)
		if err != nil || len(ids) != 0 {
			t.Fatalf("transferred source remained claimable: %d, %v", len(ids), err)
		}
		if c, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, id, f.rt, f.daemon, job.ID, false); err == nil || c != nil {
			t.Fatal("source crossed transfer")
		}
		if err := f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, id, f.rt, f.daemon, job.ID, report, false); err == nil {
			t.Fatal("previous lease committed private text after transfer")
		}
	}
	next := Actor{UserID: nextID, WorkspaceID: f.a.WorkspaceID, Human: true}
	var jobs struct{ Items []db.SeeyonMemoryUploadInfo }
	fileCall(t, s, next, "GET", "/memory/uploads?agent_id="+f.agent, nil, 200, &jobs)
	var memory memoryList
	fileCall(t, s, next, "GET", "/memory?agent_id="+f.agent, nil, 200, &memory)
	if len(jobs.Items) != 0 || len(memory.Items) != 0 {
		t.Fatal("transferred owner saw previous upload or derived entry")
	}
}
