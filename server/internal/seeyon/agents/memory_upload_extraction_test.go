package agents

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const firstFinding = "The cancelled shipment was included because the display cache ignored the warehouse."
const secondFinding = "Double clicking the retry button generated two vouchers until the request key was preserved."

func newMemoryUploadDBFixture(t *testing.T) (extractFixture, *Service) {
	t.Helper()
	f := newExtractFixture(t)
	f.fx.Cleanup(t, `DELETE FROM seeyon_memory_upload_alias WHERE workspace_id=$1`, f.a.WorkspaceID)
	f.fx.Cleanup(t, `DELETE FROM seeyon_memory_upload WHERE workspace_id=$1`, f.a.WorkspaceID)
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=metadata || '{"capabilities":["seeyon-memory-extraction-v1","seeyon-upload-extraction-v1"]}'::jsonb,status='online',last_seen_at=now() WHERE id=$1`, f.rt)
	return f, &Service{Store: f.h.Store, Host: f.h}
}
func submitUpload(t *testing.T, s *Service, a Actor, agent, request, text string, status int) []db.SeeyonMemoryUploadInfo {
	t.Helper()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	if err := form.WriteField("agent_id", agent); err != nil {
		t.Fatal(err)
	}
	if err := form.WriteField("request_id", request); err != nil {
		t.Fatal(err)
	}
	file, err := form.CreateFormFile("file", "review.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/memory/uploads", &buf)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-Workspace-ID", a.WorkspaceID)
	req.Header.Set("X-User-ID", a.UserID)
	res := testutil.Call(t, s.Router().ServeHTTP, req).Want(status)
	if status != 202 {
		return nil
	}
	var result struct{ Items []db.SeeyonMemoryUploadInfo }
	res.JSON(&result)
	return result.Items
}
func uploadCandidate(quote string) protocol.MemoryExtractionCandidate {
	return protocol.MemoryExtractionCandidate{Reviewed: true, Title: quote[:20], Summary: "Apply to this failure in the shipment service", Content: quote, Evidence: quote}
}
func TestMemoryExtractionPendingBatchesClaimOnlyStartedJobs(t *testing.T) {
	f, svc := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	var tasks, uploads []string
	for i := 0; i < 4; i++ {
		tasks = append(tasks, f.task(t, false, firstFinding, "Reported."))
		agent := f.fx.Agent(t, "Batch recipient "+NewID(), f.rt)
		upload := submitUpload(t, svc, f.a, agent, NewID(), secondFinding, 202)[0]
		uploads = append(uploads, upload.ID)
	}
	for start := 0; start < 2; start++ {
		pendingTasks, err := f.h.Store.MemoryExtractionPending(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon)
		if err != nil || !slices.Equal(pendingTasks, tasks[start:start+3]) {
			t.Fatalf("pending tasks %v, %v", pendingTasks, err)
		}
		pendingUploads, err := f.h.Store.UploadExtractionPending(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, false)
		if err != nil || !slices.Equal(pendingUploads, uploads[start:start+3]) {
			t.Fatalf("pending uploads %v, %v", pendingUploads, err)
		}
		f.claim(t, pendingTasks[0])
		if _, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, pendingUploads[0], false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMemoryUploadLifecyclePrivacyAndEvidence(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	request := NewID()
	job := submitUpload(t, s, f.a, f.agent, request, firstFinding+"\n"+secondFinding, 202)[0]
	if job.Status != "queued" || job.WaitingReason != "runtime_idle" {
		t.Fatal(job.Status, job.WaitingReason)
	}
	if r := submitUpload(t, s, f.a, f.agent, request, firstFinding+"\n"+secondFinding, 202)[0]; r.ID != job.ID {
		t.Fatal("duplicate request")
	}
	submitUpload(t, s, f.a, f.agent, request, firstFinding, 409)
	user2 := f.fx.User(t, "Other", "other-"+NewID()+"@example.test")
	f.fx.Member(t, f.a.WorkspaceID, user2, "member")
	other := Actor{WorkspaceID: f.a.WorkspaceID, UserID: user2, Human: true}
	fileCall(t, s, other, "GET", "/memory/uploads?agent_id="+f.agent, nil, 404, nil)
	fileCall(t, s, other, "POST", "/memory/uploads/"+job.ID+"/retry?agent_id="+f.agent, nil, 404, nil)
	submitUpload(t, s, other, f.agent, request, firstFinding, 404)
	if _, e := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, user2, f.rt, f.daemon, job.ID, false); e == nil {
		t.Fatal("foreign claim")
	}
	pending, e := f.h.Store.UploadExtractionPending(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, "", false)
	if e != nil || len(pending) != 1 || pending[0] != job.ID {
		t.Fatal(pending, e)
	}
	cmd, e := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, false)
	if e != nil || cmd.Source != firstFinding+"\n"+secondFinding {
		t.Fatal(e)
	}
	if _, e = f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, false); e == nil {
		t.Fatal("duplicate lease")
	}
	retry := "/memory/uploads/" + job.ID + "/retry?agent_id=" + f.agent
	var j db.SeeyonMemoryUploadInfo
	fileCall(t, s, f.a, "POST", retry, nil, 200, &j)
	if j.Status != "running" {
		t.Fatal(j.Status)
	}
	report := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{uploadCandidate(firstFinding), uploadCandidate(secondFinding)}}
	report.Candidates[0].Title = "库存缓存｜不同仓库分别核对取消的发货单"
	reportWith := func(owner string) error {
		return f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, owner, f.rt, f.daemon, job.ID, report, false)
	}
	if reportWith(user2) == nil {
		t.Fatal("foreign completion")
	}
	if e = reportWith(f.a.UserID); e != nil {
		t.Fatal(e)
	}
	if e = reportWith(f.a.UserID); e != nil {
		t.Fatal("lost acknowledgement", e)
	}
	fileCall(t, s, f.a, "POST", retry, nil, 200, &j)
	if j.Status != "completed" || len(j.ResultIds) != 2 {
		t.Fatal(j.Status, j.ResultIds)
	}
	ms := f.memories(t)
	if len(ms) != 2 {
		t.Fatal(len(ms))
	}
	for _, entry := range ms {
		if entry.Content == firstFinding && entry.Category != "库存缓存" || entry.Content == secondFinding && entry.Category != "" {
			t.Fatal("reviewed topic or legacy title lost", entry.Category)
		}
	}
	m := ms[0]
	if !m.CanEdit || m.SourceFile != "review.txt" || m.SourcePath != "review.txt" || m.Content != m.SourceEvidence || m.LoadMode != "on_demand" || m.UpdatedBy != f.a.UserID {
		t.Fatal("invalid projection")
	}
	fileCall(t, s, f.a, "PATCH", "/memory/"+m.ID, map[string]any{"checksum": m.Checksum, "content": "Edited by the author"}, 200, &m)
	if m.SourcePath != "review.txt" || m.Content != "Edited by the author" || m.SourceEvidence == "" {
		t.Fatal("lost provenance")
	}
	f.fx.Exec(t, `UPDATE agent SET owner_id=$2 WHERE id=$1`, f.agent, user2)
	var mems memoryList
	fileCall(t, s, other, "GET", "/memory?agent_id="+f.agent, nil, 200, &mems)
	if len(mems.Items) > 0 {
		t.Fatal("ownership transfer leaked uploads")
	}
	fileCall(t, s, other, "PATCH", "/memory/"+m.ID, map[string]any{"checksum": m.Checksum, "content": "new owner"}, 404, nil)
}
func TestMemoryUploadUnboundManualStartAndSafeFailureRetry(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	f.fx.Exec(t, `UPDATE agent SET runtime_id=NULL WHERE id=$1`, f.agent)
	j := submitUpload(t, s, f.a, f.agent, NewID(), firstFinding+"\n"+secondFinding, 202)[0]
	if j.WaitingReason != "runtime_required" {
		t.Fatal(j.WaitingReason)
	}
	f.fx.Exec(t, `UPDATE agent SET runtime_id=$2 WHERE id=$1`, f.agent, f.rt)
	var list struct{ Items []db.SeeyonMemoryUploadInfo }
	fileCall(t, s, f.a, "GET", "/memory/uploads?agent_id="+f.agent, nil, 200, &list)
	if list.Items[0].WaitingReason != "manual_start" {
		t.Fatal(list)
	}
	pending, e := f.h.Store.UploadExtractionPending(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, "", false)
	if e != nil || len(pending) != 0 {
		t.Fatal("unpinned text dispatched", pending, e)
	}
	retry := "/memory/uploads/" + j.ID + "/retry?agent_id=" + f.agent
	fileCall(t, s, f.a, "POST", retry, nil, 200, &j)
	claim := func() *protocol.MemoryExtractionCommand {
		cmd, e := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, false)
		if e != nil {
			t.Fatal(e)
		}
		return cmd
	}
	cmd := claim()
	r := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{uploadCandidate(firstFinding), uploadCandidate("We guessed this voucher outcome.")}}
	if e = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, r, false); e != nil {
		t.Fatal(e)
	}
	fileCall(t, s, f.a, "GET", "/memory/uploads?agent_id="+f.agent, nil, 200, &list)
	if list.Items[0].Status != "failed" || list.Items[0].ErrorCode != "invalid_experience" || len(f.memories(t)) != 0 {
		t.Fatal("partial save", list.Items[0])
	}
	fileCall(t, s, f.a, "POST", retry, nil, 200, &j)
	next := claim()
	if e = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, r, false); e == nil {
		t.Fatal("stale token accepted")
	}
	r.ClaimToken = next.ClaimToken
	r.Candidates = r.Candidates[:1]
	if e = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, r, false); e != nil {
		t.Fatal(e)
	}
	if len(f.memories(t)) != 1 {
		t.Fatal("retry lost result")
	}
}
func TestMemoryUploadDelayedRetryCanOnlyRestartTheObservedFailure(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	job := submitUpload(t, s, f.a, f.agent, NewID(), firstFinding, 202)[0]
	retry := "/memory/uploads/" + job.ID + "/retry?agent_id=" + f.agent
	failRun := func() db.SeeyonMemoryUploadInfo {
		t.Helper()
		cmd, e := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, false)
		if e != nil {
			t.Fatal(e)
		}
		e = f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken}, false)
		if e != nil {
			t.Fatal(e)
		}
		var history struct{ Items []db.SeeyonMemoryUploadInfo }
		fileCall(t, s, f.a, "GET", "/memory/uploads?agent_id="+f.agent, nil, 200, &history)
		if len(history.Items) != 1 || history.Items[0].Status != "failed" {
			t.Fatal("missing failure to retry")
		}
		return history.Items[0]
	}
	retryOf := func(failure db.SeeyonMemoryUploadInfo) string {
		return retry + "&expected_updated_at=" + url.QueryEscape(failure.UpdatedAt.Time.Format(time.RFC3339Nano))
	}
	first := failRun()
	var current db.SeeyonMemoryUploadInfo
	fileCall(t, s, f.a, "POST", retryOf(first), nil, 200, &current)
	if current.Status != "queued" {
		t.Fatal("explicit retry did not enqueue")
	}
	second := failRun()
	fileCall(t, s, f.a, "POST", retryOf(first), nil, 200, &current)
	if current.Status != "failed" || !current.UpdatedAt.Time.Equal(second.UpdatedAt.Time) {
		t.Fatal("delayed duplicate retry enqueued a third model run")
	}
	fileCall(t, s, f.a, "POST", retryOf(second), nil, 200, &current)
	if current.Status != "queued" {
		t.Fatal("fresh retry was blocked")
	}
}

func TestMemoryUploadConcurrentBatchQuotaAndReplay(t *testing.T) {
	f, _ := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	store := f.h.Store
	in := uploadInput{agent: f.agent, request: NewID(), filename: "review.txt", raw: []byte(firstFinding)}
	run := func(n int, identical bool) (ok, tooMany int) {
		var wg sync.WaitGroup
		var lock sync.Mutex
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := in
				if !identical {
					req.request = NewID()
					req.raw = []byte(req.request)
				}
				req.content = string(req.raw)
				rows, e := store.enqueueUpload(ctx, f.a, req)
				lock.Lock()
				defer lock.Unlock()
				var api *APIError
				if errors.As(e, &api) && api.Code == "memory_upload_queue_full" {
					tooMany++
					return
				}
				if e != nil || len(rows) != 1 {
					t.Errorf("batch enqueue failed: %v", e)
					return
				}
				ok++
			}()
		}
		wg.Wait()
		return
	}
	if ok, bad := run(12, true); ok != 12 || bad != 0 {
		t.Fatalf("replay %d/%d", ok, bad)
	}
	if ok, bad := run(136, false); ok != 127 || bad != 9 {
		t.Fatalf("quota %d/%d", ok, bad)
	}
	var n int
	if e := store.Pool.QueryRow(ctx, `select count(*) from seeyon_memory_upload where owner_id=$1`, f.a.UserID).Scan(&n); e != nil || n != 128 {
		t.Fatal(n, e)
	}
}
func TestMemoryUploadRejectsMalformedMultipart(t *testing.T) {
	for _, mode := range []string{"extra", "duplicate", "bad-name"} {
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		_ = form.WriteField("agent_id", NewID())
		_ = form.WriteField("request_id", NewID())
		name := "doc.md"
		if mode == "bad-name" {
			name = "../doc.md"
		}
		p, _ := form.CreateFormFile("file", name)
		_, _ = p.Write([]byte(strings.Repeat("note", 10)))
		if mode == "duplicate" {
			_ = form.WriteField("request_id", NewID())
		}
		if mode == "extra" {
			_ = form.WriteField("agent", "surprise")
		}
		_ = form.Close()
		req := httptest.NewRequest("POST", "/memory/uploads", &buf)
		req.Header.Set("Content-Type", form.FormDataContentType())
		if _, e := readUpload(httptest.NewRecorder(), req); e == nil {
			t.Fatal(mode)
		}
	}
}

func TestMemoryUploadDiscardAndRouteChange(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	key := NewID()
	j := submitUpload(t, s, f.a, f.agent, key, firstFinding, 202)[0]
	url := "/memory/uploads/" + j.ID + "?agent_id=" + f.agent
	other := f.fx.User(t, "Other", "other-"+NewID()+"@example.test")
	f.fx.Member(t, f.a.WorkspaceID, other, "member")
	fileCall(t, s, Actor{WorkspaceID: f.a.WorkspaceID, UserID: other, Human: true}, "DELETE", url, nil, 404, nil)
	// A new route on the same local machine still needs an explicit user choice.
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{memory_extraction_route}',to_jsonb(repeat('b',64))) WHERE id=$1`, f.rt)
	ids, e := f.h.Store.UploadExtractionPending(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, false)
	if e != nil || len(ids) > 0 {
		t.Fatal(ids, e)
	}
	if _, e = f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, false); e == nil {
		t.Fatal("document was released to new route")
	}
	fileCall(t, s, f.a, "DELETE", url, nil, 200, nil)
	fileCall(t, s, f.a, "DELETE", url, nil, 200, nil)
	submitUpload(t, s, f.a, f.agent, key, firstFinding, 410)
	fileCall(t, s, f.a, "POST", "/memory/uploads/"+j.ID+"/retry?agent_id="+f.agent, nil, 410, nil)
	var content string
	if e = f.h.Store.Pool.QueryRow(ctx, `select content from seeyon_memory_upload where id=$1`, j.ID).Scan(&content); e != nil || content != "" {
		t.Fatal("discarded raw document retained", e)
	}
	var history struct{ Items []db.SeeyonMemoryUploadInfo }
	fileCall(t, s, f.a, "GET", "/memory/uploads?agent_id="+f.agent, nil, 200, &history)
	if len(history.Items) != 0 {
		t.Fatal("discarded source displayed")
	}
}

func TestMemoryUploadDistinctFindingsCanCiteSameParagraph(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	paragraph := firstFinding + " " + secondFinding
	job := submitUpload(t, s, f.a, f.agent, NewID(), paragraph, 202)[0]
	cmd, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	first, second := uploadCandidate(firstFinding), uploadCandidate(secondFinding)
	first.Evidence, second.Evidence = paragraph, paragraph
	report := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{first, first, second}}
	for i := 0; i < 2; i++ {
		if err := f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, report, false); err != nil {
			t.Fatal(err)
		}
	}
	items := f.memories(t)
	if len(items) != 2 || items[0].Content == items[1].Content || items[0].SourceEvidence != paragraph || items[1].SourceEvidence != paragraph {
		t.Fatal("expected two distinct findings with the original shared citation")
	}
}

func TestMemoryUploadCoalescesIndependentSelectionsAndPreservesEdits(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	store := f.h.Store
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	in := uploadInput{agent: f.agent, filename: "review.zip", request: NewID(), raw: uploadZIP(t, []uploadFixture{{"A.md", firstFinding}, {"B.txt", secondFinding}})}
	batch, err := store.enqueueUpload(ctx, f.a, in)
	if err != nil {
		t.Fatal(err)
	}
	kept := batch[0]
	alias := in
	alias.request = NewID()
	replay := func(req uploadInput) []db.SeeyonMemoryUploadInfo {
		t.Helper()
		rows, e := store.enqueueUpload(ctx, f.a, req)
		if e != nil {
			t.Fatal(e)
		}
		return rows
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			copy := in
			copy.request = NewID()
			rows, e := store.enqueueUpload(ctx, f.a, copy)
			if e != nil || len(rows) != 1 || rows[0].ID != kept.ID {
				t.Errorf("independent submission did not reuse canonical batch: %v", e)
			}
		}()
	}
	wg.Wait()
	if rows := replay(alias); rows[0].RequestID != in.request {
		t.Fatal("missing canonical ID")
	}
	var receipt struct{ Items []db.SeeyonMemoryUploadInfo }
	fileCall(t, s, f.a, "GET", "/memory/uploads/requests/"+alias.request+"?agent_id="+f.agent, nil, 200, &receipt)
	if len(receipt.Items) != 1 || receipt.Items[0].RequestID != in.request {
		t.Fatal("lost alias receipt cannot be recovered")
	}

	conflict := alias
	conflict.raw = []byte("changed")
	if _, e := store.enqueueUpload(ctx, f.a, conflict); e == nil {
		t.Fatal("alias accepted different bytes")
	}
	claim, e := store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, kept.ID, true)
	if e != nil || !bytes.Equal(claim.Archive, in.raw) {
		t.Fatal("canonical job lost original archive", e)
	}
	c := uploadCandidate(secondFinding)
	c.SourcePath = "B.txt"
	report := protocol.MemoryExtractionReport{ClaimToken: claim.ClaimToken, ArchiveCoverage: testReviewed(t, claim), Candidates: []protocol.MemoryExtractionCandidate{c}}
	if e = store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, kept.ID, report, true); e != nil {
		t.Fatal(e)
	}
	m := f.memories(t)[0]
	fileCall(t, s, f.a, "PATCH", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum, "content": "Edited"}, 200, &m)
	fresh := in
	fresh.request = NewID()
	if rows := replay(fresh); len(rows) != 1 || rows[0].Status != "completed" || rows[0].ResultIds[0] != m.ID || f.memories(t)[0].Content != "Edited" {
		t.Fatal("new selection replaced edited experience")
	}
	fileCall(t, s, f.a, "DELETE", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum}, 200, nil)
	fresh.request = NewID()
	replay(fresh)
	if n := len(f.memories(t)); n != 0 {
		t.Fatal("deleted experience returned")
	}
	newName := in
	newName.filename = "separate-source.zip"
	newName.request = NewID()
	if replay(newName)[0].RequestID == in.request {
		t.Fatal("different source filename deduplicated")
	}

	discardedAlias := newName
	discardedAlias.request = NewID()
	if rows := replay(discardedAlias); rows[0].RequestID != newName.request {
		t.Fatal("new alias did not point to its source")
	}
	for _, j := range replay(newName) {
		fileCall(t, s, f.a, "DELETE", "/memory/uploads/"+j.ID+"?agent_id="+f.agent, nil, 200, nil)
	}
	// A fresh selection of an entirely discarded upload starts a new generation.
	next := newName
	next.request = NewID()
	if rows := replay(next); len(rows) != 1 || rows[0].RequestID != next.request {
		t.Fatal("cannot intentionally restore discarded batch")
	}
	for _, removed := range []uploadInput{newName, discardedAlias} {
		_, e := store.enqueueUpload(ctx, f.a, removed)
		var api *APIError
		if !errors.As(e, &api) || api.Status != 410 {
			t.Fatalf("old discarded upload or alias replayed: %v", e)
		}
	}

	var count int
	if e = store.Pool.QueryRow(ctx, "SELECT count(*) FROM seeyon_memory_upload WHERE owner_id=$1", f.a.UserID).Scan(&count); e != nil || count != 3 {
		t.Fatalf("stored jobs %d: %v", count, e)
	}
}

func TestReselectedUploadReturnsToVisibleHistory(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	job := submitUpload(t, s, f.a, f.agent, NewID(), firstFinding, 202)[0]
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET status='completed',created_at=now()-interval '1 day', updated_at=now()-interval '1 day' WHERE id=$1`, job.ID)
	f.fx.Exec(t, `INSERT INTO seeyon_memory_upload (id,workspace_id,owner_id,agent_id,request_id,fingerprint,filename,path,content,runtime_id,daemon_id,route,model,status)
	SELECT gen_random_uuid()::text,$1,$2,$3,gen_random_uuid()::text,'other','later.md','later.md','','','','','','completed' FROM generate_series(1,50)`, f.a.WorkspaceID, f.a.UserID, f.agent)
	list := func() []db.SeeyonMemoryUploadInfo {
		var got struct{ Items []db.SeeyonMemoryUploadInfo }
		fileCall(t, s, f.a, "GET", "/memory/uploads?agent_id="+f.agent, nil, 200, &got)
		return got.Items
	}
	for _, row := range list() {
		if row.ID == job.ID {
			t.Fatal("test does not cross the history cutoff")
		}
	}
	again := submitUpload(t, s, f.a, f.agent, NewID(), firstFinding, 202)[0]
	rows := list()
	if again.ID != job.ID || len(rows) != 50 || rows[0].ID != job.ID || rows[0].Status != "completed" {
		t.Fatal("reselected upload vanished after list refresh")
	}
}

func TestMemoryUploadArchiveRequiresCapableRuntimeAndCitesOriginalFile(t *testing.T) {
	f, s := newMemoryUploadDBFixture(t)
	ctx := context.Background()
	path := "deep/inside/私有经验.md"
	blob := uploadZIP(t, []uploadFixture{{path, firstFinding}, {"leaf.txt", secondFinding}})
	input := uploadInput{agent: f.agent, request: NewID(), filename: "来源.zip", raw: blob}
	rows, err := f.h.Store.enqueueUpload(ctx, f.a, input)
	if err != nil || len(rows) != 1 {
		t.Fatalf("enqueue: %v", err)
	}
	job := rows[0]
	if job.WaitingReason != "runtime_required" {
		t.Fatal(job.WaitingReason)
	}
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1"]'::jsonb) WHERE id=$1`, f.rt)
	fileCall(t, s, f.a, "POST", "/memory/uploads/"+job.ID+"/retry?agent_id="+f.agent, nil, 200, nil)
	if cmd, e := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, true); e == nil || cmd != nil {
		t.Fatal("old registered runtime obtained archive requiring coverage")
	}
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	retry := "/memory/uploads/" + job.ID + "/retry?agent_id=" + f.agent
	start := func() { fileCall(t, s, f.a, "POST", retry, nil, 200, nil) }
	start()
	claim := func(capable bool) (*protocol.MemoryExtractionCommand, error) {
		return f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, capable)
	}
	if cmd, err := claim(false); err == nil || cmd != nil {
		t.Fatal("text-only client obtained the ZIP")
	}
	cmd, err := claim(true)
	if err != nil || !bytes.Equal(cmd.Archive, blob) || cmd.Source != "" {
		t.Fatalf("expected original bytes: %v", err)
	}
	c := uploadCandidate(firstFinding)
	c.SourcePath = "leaf.txt"
	report := func(claim *protocol.MemoryExtractionCommand, c protocol.MemoryExtractionCandidate) error {
		return f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, protocol.MemoryExtractionReport{ClaimToken: claim.ClaimToken, ArchiveCoverage: testReviewed(t, claim), Candidates: []protocol.MemoryExtractionCandidate{c}}, true)
	}
	if err = report(cmd, c); err != nil {
		t.Fatal(err)
	}
	if len(f.memories(t)) != 0 {
		t.Fatal("mismatched source path accepted")
	}
	start()
	cmd, err = claim(true)
	if err != nil {
		t.Fatal(err)
	}
	c.SourcePath = path
	if err = report(cmd, c); err != nil {
		t.Fatal(err)
	}
	if err = report(cmd, c); err != nil {
		t.Fatal(err)
	}
	ms := f.memories(t)
	if len(ms) != 1 || ms[0].SourcePath != path || ms[0].SourceEvidence != firstFinding {
		t.Fatal("missing citation or duplicate archive result")
	}
}

func TestCompatibleUploadSurvivesGatewayQuota(t *testing.T) {
	f, svc := newMemoryUploadDBFixture(t)
	f.fx.Exec(t, "UPDATE agent_runtime SET provider='opencode' WHERE id=$1", f.rt)
	job := submitUpload(t, svc, f.a, f.agent, NewID(), firstFinding, 202)[0]
	ctx := context.Background()
	claim := func() *protocol.MemoryExtractionCommand {
		t.Helper()
		c, err := f.h.Store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, false)
		if err != nil || !c.QuotaBackoff {
			t.Fatal("missing compatible upload", err)
		}
		return c
	}
	report := func(r protocol.MemoryExtractionReport) {
		t.Helper()
		if err := f.h.Store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, job.ID, r, false); err != nil {
			t.Fatal(err)
		}
	}
	for range maxExtractionAttempts + 1 {
		r := protocol.MemoryExtractionReport{ClaimToken: claim().ClaimToken, ErrorCode: "quota_deferred"}
		report(r)
		report(r)
		var waiting bool
		f.fx.QueryRow(t, "SELECT status='queued' AND attempts=0 AND available_at > now()+interval '4 minutes' FROM seeyon_memory_upload WHERE id=$1", job.ID).Scan(&waiting)
		if !waiting {
			t.Fatal("lost queued upload or consumed retry budget")
		}
		f.fx.Exec(t, "UPDATE seeyon_memory_upload SET available_at=now() WHERE id=$1", job.ID)
	}
	report(protocol.MemoryExtractionReport{ClaimToken: claim().ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{uploadCandidate(firstFinding)}})
	if got := f.memories(t); len(got) != 1 {
		t.Fatalf("want one recovered finding, got %d", len(got))
	}
}
