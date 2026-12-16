package agents

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory/uploadarchive"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestUploadRevisionCannotBeRewoundByOldRequestsAndReports(t *testing.T) {
	f, _ := newMemoryUploadDBFixture(t)
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	ctx := context.Background()
	cases := func(name, body string) uploadInput {
		return uploadInput{agent: f.agent, request: NewID(), filename: name, raw: uploadZIP(t, []uploadFixture{{"notes/one.md", firstFinding}, {"notes/two.md", body}})}
	}
	submit := func(in uploadInput) db.SeeyonMemoryUploadInfo {
		t.Helper()
		rows, err := f.h.Store.enqueueUpload(ctx, f.a, in)
		if err != nil || len(rows) != 1 {
			t.Fatalf("enqueue: %v", err)
		}
		return rows[0]
	}
	claim := func(id string) *protocol.MemoryExtractionCommand {
		t.Helper()
		cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id, true)
		if err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	report := func(c *protocol.MemoryExtractionCommand, candidates ...protocol.MemoryExtractionCandidate) error {
		return f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, c.ID, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, ArchiveCoverage: testReviewed(t, c), Candidates: candidates}, true)
	}
	base := cases("春季活动.zip", secondFinding)
	j1 := submit(base)
	c1 := claim(j1.ID)
	first, second := uploadCandidate(firstFinding), uploadCandidate(secondFinding)
	first.SourcePath = "notes/one.md"
	second.SourcePath = "notes/two.md"
	if err := report(c1, first, second); err != nil {
		t.Fatal(err)
	}
	next := cases(base.filename, secondFinding+" The limit is now 15.")
	j2 := submit(next)
	c2 := claim(j2.ID)
	if c2.ArchiveDelta == nil || len(c2.ArchiveDelta.Paths) != 1 || c2.ArchiveDelta.Paths[0] != "notes/two.md" {
		t.Fatalf("incorrect delta: %+v", c2.ArchiveDelta)
	}
	// A fresh selection deliberately reverts to the earlier version; a
	// transport replay of its old request has entirely different semantics.
	revert := base
	revert.request = NewID()
	current := submit(revert)
	if current.ID == j1.ID || current.ID == j2.ID || current.Status != "completed" || len(current.ResultIds) != 2 {
		t.Fatalf("missing new authoritative revision: %+v", current)
	}
	var counts uploadDeltaCounts
	if err := json.Unmarshal(current.DeltaCounts, &counts); err != nil || counts.Unchanged != 2 {
		t.Fatalf("bad counts: %+v %v", counts, err)
	}
	if replay := submit(base); replay.ID != j1.ID {
		t.Fatal("historical request did not replay its old receipt")
	}
	if err := report(c2, second); err == nil {
		t.Fatal("superseded lease was allowed to write")
	}
	if got := submit(next); got.ID != j2.ID || got.ErrorCode != "source_superseded" {
		t.Fatal("historical superseded receipt was not stable")
	}
	fall := base
	fall.request = NewID()
	fall.filename = "秋季活动.zip"
	j3 := submit(fall)
	if j3.Status != "queued" || claim(j3.ID).ArchiveDelta != nil {
		t.Fatal("identical inner documents conflated distinct activities named by their outer archives")
	}
}

func TestArchiveFamilyNameDoesNotEraseCampaign(t *testing.T) {
	for _, p := range [][2]string{{"门店复盘_2026-11-27.zip", "门店复盘_2026-11-28.zip"}, {"门店复盘_v1.zip", "门店复盘_v2.1.zip"}} {
		if archiveFamilyName(p[0]) != archiveFamilyName(p[1]) {
			t.Fatal("versioned filename differs")
		}
	}
	if archiveFamilyName("春季活动_v1.zip") == archiveFamilyName("秋季活动_v1.zip") {
		t.Fatal("activity distinction was erased")
	}
}

func TestDatedUploadRenameNeedsAnIndependentRoot(t *testing.T) {
	old, next := "充值活动_2026-01-01.zip", "充值活动_2026-02-01.zip"
	template := uploadarchive.Manifest{"common/rules.md": {}}
	if comparableUploadNames(old, next, template) {
		t.Fatal("date-specific campaigns shared a generic template")
	}
	same := uploadarchive.Manifest{"充值活动_2026-01-01/rules.md": {}}
	if !comparableUploadNames(old, next, same) {
		t.Fatal("retained explicit package identity ignored")
	}
}

func TestUploadRevertingSuccessfulRevisionCreatesNewJobAndRestoresSameID(t *testing.T) {
	f, _ := newMemoryUploadDBFixture(t)
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	ctx := context.Background()
	path := "release/receiving.md"
	apply := func(value string) (db.SeeyonMemoryUploadInfo, Memory) {
		t.Helper()
		quote := "Only a signed receiving difference exceeding " + value + " grams goes to inspection."
		raw := uploadZIP(t, []uploadFixture{{path, "# Local shipping campaign\n## Receiving tolerance\n" + quote + "\n"}})
		in := uploadInput{agent: f.agent, request: NewID(), filename: "Release review.zip", raw: raw}
		js, e := f.h.Store.enqueueUpload(ctx, f.a, in)
		if e != nil || len(js) != 1 {
			t.Fatal(e)
		}
		j := js[0]
		c, e := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, true)
		if e != nil {
			t.Fatal(e)
		}
		candidate := uploadCandidate(quote)
		candidate.SourcePath = path
		r := protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, ArchiveCoverage: testReviewed(t, c), Candidates: []protocol.MemoryExtractionCandidate{candidate}}
		if e = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, r, true); e != nil {
			t.Fatal(e)
		}
		mem := f.memories(t)
		if len(mem) != 1 || mem[0].Content != quote {
			t.Fatalf("revision for %s was not authoritative", value)
		}
		return j, mem[0]
	}
	a, first := apply("31")
	b, second := apply("35")
	reverted, third := apply("31")
	if b.ID == a.ID || reverted.ID == a.ID || reverted.ID == b.ID || first.ID != second.ID || first.ID != third.ID {
		t.Fatal("historical fingerprint blocked legitimate rollback")
	}
}

func TestDeltaDropsUnchangedCitationButRejectsFabricatedQuote(t *testing.T) {
	ctx := context.Background()
	path := "doc.md"
	raw := uploadZIP(t, []uploadFixture{{path, firstFinding + "\n" + secondFinding}})
	snap, err := snapshotUpload(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	p := uploadDeltaPlan{Changed: map[string]bool{path: true}, Delta: &protocol.MemoryArchiveDelta{Paths: []string{path}, Ranges: map[string][]protocol.MemoryArchiveRange{path: {{Start: int64(len(firstFinding) + 1), End: int64(len(firstFinding) + 1 + len(secondFinding))}}}}}
	a, b := uploadCandidate(firstFinding), uploadCandidate(secondFinding)
	a.SourcePath, b.SourcePath = path, path
	got, err := deltaCandidates(ctx, snap, p, []protocol.MemoryExtractionCandidate{a, b})
	if err != nil || len(got) != 1 || got[0].Evidence != secondFinding {
		t.Fatal("unchanged paragraph entered claim", err)
	}
	a.Evidence = "There is no such passage in the uploaded source."
	if _, err = deltaCandidates(ctx, snap, p, []protocol.MemoryExtractionCandidate{a}); err == nil {
		t.Fatal("fabricated citation silently ignored")
	}
}

func TestLegacyQueuedUploadsOfSameFilenameConvergeOnLatest(t *testing.T) {
	f, _ := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	enqueue := func(name, body string) string {
		in := uploadInput{agent: f.agent, request: NewID(), filename: name, raw: uploadZIP(t, []uploadFixture{{"one.txt", body}})}
		rows, err := f.h.Store.enqueueUpload(ctx, f.a, in)
		if err != nil {
			t.Fatal(err)
		}
		return rows[0].ID
	}
	j1 := enqueue("before.zip", firstFinding)
	j2 := enqueue("after.zip", secondFinding)
	f.fx.Exec(t, `DELETE FROM seeyon_memory_upload_lineage WHERE workspace_id=$1`, f.a.WorkspaceID)
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET source_key='',filename='legacy.zip',path='legacy.zip',created_at=now()-interval '1 hour' WHERE id=$1`, j1)
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET source_key='',filename='legacy.zip',path='legacy.zip' WHERE id=$1`, j2)
	claim := func(id string) (*protocol.MemoryExtractionCommand, error) {
		return f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id, true)
	}
	if c, err := claim(j1); c != nil || err == nil {
		t.Fatal("stale legacy job claimed")
	}
	var st, reason string
	if err := f.h.Store.Pool.QueryRow(ctx, `select status,error_code from seeyon_memory_upload where id=$1`, j1).Scan(&st, &reason); err != nil || st != "failed" || reason != "source_superseded" {
		t.Fatal(st, reason, err)
	}
	c, err := claim(j2)
	if err != nil {
		t.Fatal(err)
	}
	m := uploadCandidate(secondFinding)
	m.SourcePath = "one.txt"
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j2, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, ArchiveCoverage: testReviewed(t, c), Candidates: []protocol.MemoryExtractionCandidate{m}}, true); err != nil {
		t.Fatal(err)
	}
	got := f.memories(t)
	if len(got) != 1 || got[0].Content != secondFinding {
		t.Fatal("latest legacy archive did not finish")
	}
}

func TestExactLegacyReceiptBackfillsAnchorsAndManifestWithoutChangingMemory(t *testing.T) {
	f, _ := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	paragraph := firstFinding + " " + secondFinding
	in := uploadInput{agent: f.agent, request: NewID(), filename: "legacy.zip", raw: uploadZIP(t, []uploadFixture{{"a.txt", paragraph}, {"b.txt", secondFinding}})}
	submit := func(x uploadInput) db.SeeyonMemoryUploadInfo {
		rs, err := f.h.Store.enqueueUpload(ctx, f.a, x)
		if err != nil {
			t.Fatal(err)
		}
		return rs[0]
	}
	baseline := submit(in)
	c, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, baseline.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	m := uploadCandidate(firstFinding)
	m.SourcePath = "a.txt"
	m.Evidence = paragraph
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, baseline.ID, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, ArchiveCoverage: testReviewed(t, c), Candidates: []protocol.MemoryExtractionCandidate{m}}, true); err != nil {
		t.Fatal(err)
	}
	before := f.memories(t)[0]
	f.fx.Exec(t, `DELETE FROM seeyon_memory_upload_lineage WHERE workspace_id=$1`, f.a.WorkspaceID)
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET source_key='',delta_counts=NULL,coverage_counts=NULL WHERE id=$1`, baseline.ID)
	f.fx.Exec(t, `UPDATE seeyon_agent_memory SET data=data-'upload_anchor' WHERE id=$1`, before.ID)
	oldRequest := in.request
	if submit(in).ID != baseline.ID {
		t.Fatal("lost request replayed a completed import")
	}
	in.request = NewID()
	repair := submit(in)
	if repair.ID == baseline.ID || repair.Status != "queued" {
		t.Fatal("old coverage was treated as complete")
	}
	in.request = NewID()
	if submit(in).ID != repair.ID {
		t.Fatal("two selections queued the same repair twice")
	}
	in.request = oldRequest
	if submit(in).ID != baseline.ID {
		t.Fatal("repair rebound the old request ID")
	}
	c, err = f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, repair.ID, true)
	if err != nil || c.ArchiveDelta != nil {
		t.Fatal("repair must review every member", err)
	}
	bCandidate := uploadCandidate(secondFinding)
	bCandidate.SourcePath = "b.txt"
	extra := uploadCandidate(secondFinding)
	extra.SourcePath = "a.txt"
	extra.Evidence = paragraph
	// Two paraphrased, independently grounded findings cannot both silently
	// consume the same legacy ID when neither identifies the old answer exactly.
	paraphrase := m
	paraphrase.Title = "Alternative diagnosis"
	paraphrase.Content = "The warehouse identifier was absent from the display cache."
	uncertain := protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, ArchiveCoverage: testReviewed(t, c), Candidates: []protocol.MemoryExtractionCandidate{extra, paraphrase}}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, repair.ID, uncertain, true); err != nil {
		t.Fatal(err)
	}
	if got := f.memories(t); len(got) != 1 || got[0].Checksum != before.Checksum {
		t.Fatal("ambiguous coverage repair overwrote prior data")
	}
	var reason string
	if e := f.h.Store.Pool.QueryRow(ctx, `SELECT error_code FROM seeyon_memory_upload WHERE id=$1`, repair.ID).Scan(&reason); e != nil || reason != "unresolved_update" {
		t.Fatal(reason, e)
	}
	fileCall(t, &Service{Store: f.h.Store, Host: f.h}, f.a, "POST", "/memory/uploads/"+repair.ID+"/retry?agent_id="+f.agent, nil, 200, nil)
	c, err = f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, repair.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	report := protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, ArchiveCoverage: testReviewed(t, c), Candidates: []protocol.MemoryExtractionCandidate{extra, m, bCandidate}}
	if err = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, repair.ID, report, true); err != nil {
		t.Fatal(err)
	}
	var preserved bool
	for _, x := range f.memories(t) {
		if x.ID == before.ID && x.Checksum == before.Checksum {
			preserved = true
		}
	}
	if !preserved || len(f.memories(t)) != 3 {
		t.Fatal("repair lost an existing row or duplicated results")
	}
	in.request = NewID()
	if got := submit(in); got.ID != repair.ID || got.Status != "completed" || len(got.ResultIds) != 3 {
		t.Fatal("verified ZIP not reused", got.Status)
	}
	var anchored bool
	if e := f.h.Store.Pool.QueryRow(ctx, `SELECT data?'upload_anchor' FROM seeyon_agent_memory WHERE id=$1`, before.ID).Scan(&anchored); e != nil || !anchored {
		t.Fatal("failed to enrich existing evidence in place", e)
	}
	in.request = NewID()
	in.raw = uploadZIP(t, []uploadFixture{{"a.txt", paragraph}, {"b.txt", secondFinding + " Extra."}})
	j := submit(in)
	c, err = f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, true)
	if err != nil || c.ArchiveDelta == nil || len(c.ArchiveDelta.Paths) != 1 || c.ArchiveDelta.Paths[0] != "b.txt" {
		t.Fatal("legacy snapshot did not narrow next review", err)
	}
}

func TestArchiveRenameNeverUsesForeignSourceTree(t *testing.T) {
	for _, dimension := range []string{"owner", "workspace", "agent"} {
		t.Run(dimension, func(t *testing.T) {
			f, _ := newMemoryUploadDBFixture(t)
			ctx := context.Background()
			f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
			in := uploadInput{agent: f.agent, request: NewID(), filename: "template_v2.zip", raw: uploadZIP(t, []uploadFixture{{"root/a.txt", firstFinding}, {"root/b.txt", secondFinding}})}
			snap, err := snapshotUpload(ctx, in.raw)
			if err != nil {
				t.Fatal(err)
			}
			m, err := json.Marshal(snap.manifest)
			if err != nil {
				t.Fatal(err)
			}
			ws, owner, agent := f.a.WorkspaceID, f.a.UserID, f.agent
			switch dimension {
			case "owner":
				owner = NewID()
			case "workspace":
				ws = NewID()
			case "agent":
				agent = NewID()
			}
			// IDs remain globally unique; stale metadata can still exist after
			// an ownership/workspace transfer, until retention catches up.
			foreign := NewID()
			f.fx.Exec(t, `INSERT INTO seeyon_memory_upload_lineage(workspace_id,owner_id,agent_id,source_key,latest_job,head_job,last_filename,tree_key,manifest,result_ids)
 VALUES($1,$2,$3,'template_v1.zip',$4,$4,'template_v1.zip',$5,$6,ARRAY[$7::text])`, ws, owner, agent, NewID(), snap.treeKey, m, foreign)
			f.fx.Cleanup(t, `DELETE FROM seeyon_memory_upload_lineage WHERE workspace_id=$1 AND owner_id=$2 AND agent_id=$3`, ws, owner, agent)
			q := db.New(f.h.Store.Pool)
			for _, n := range []string{"template_v1.zip", "template_v2.zip"} {
				once := in
				once.filename = n
				key, e := sourceForUpload(ctx, q, f.a, once, snap)
				if e != nil || key != n {
					t.Fatal("foreign source key leaked", key, e)
				}
				if _, e = q.SeeyonUploadSource(ctx, db.SeeyonUploadSourceParams{WorkspaceID: f.a.WorkspaceID, OwnerID: f.a.UserID, AgentID: f.agent, SourceKey: "template_v1.zip"}); e == nil {
					t.Fatal("foreign manifest or result IDs readable")
				}
			}
			js, e := f.h.Store.enqueueUpload(ctx, f.a, in)
			if e != nil || len(js) != 1 || len(js[0].ResultIds) != 0 || js[0].Status != "queued" {
				t.Fatal("foreign archive reused", e)
			}
			c, e := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, js[0].ID, true)
			if e != nil || c.ArchiveDelta != nil {
				t.Fatal("foreign history influenced claim", e)
			}
		})
	}
}
