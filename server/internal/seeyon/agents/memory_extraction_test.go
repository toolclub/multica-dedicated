package agents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type extractFixture struct {
	h                          *PlatformHost
	fx                         *testutil.Fixture
	a                          Actor
	rt, daemon, agent, project string
}

func newExtractFixture(t *testing.T) extractFixture {
	h, fx, a, rt, daemon := hostFixture(t)
	agent := fx.Agent(t, "Background recorder", rt)
	fx.Exec(t, "UPDATE agent_runtime SET metadata=$2 WHERE id=$1", rt, `{"capabilities":["seeyon-memory-extraction-v1"],"memory_extraction_route":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
	for _, table := range []string{"seeyon_agent_memory_extraction", "seeyon_agent_memory_event", "seeyon_agent_memory"} {
		fx.Cleanup(t, "DELETE FROM "+table+" WHERE workspace_id=$1", a.WorkspaceID)
	}
	return extractFixture{h, fx, a, rt, daemon, agent, fx.Project(t, "Extraction scope")}
}
func (f extractFixture) task(t *testing.T, chat bool, text, output string) string {
	t.Helper()
	cols := testutil.Cols{"runtime_id": f.rt, "status": "running", "originator_user_id": f.a.UserID, "originator_source": "direct_human", "accountable_user_id": f.a.UserID, "workspace_id": f.a.WorkspaceID}
	if chat {
		cs := f.fx.ChatSession(t, f.agent, testutil.Cols{"project_id": f.project})
		cols["chat_session_id"] = cs
		task := f.fx.Task(t, f.agent, cols)
		f.fx.Exec(t, "UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1", task)
		f.fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": cs, "role": "user", "task_id": task, "content": text})
		f.fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": cs, "role": "user", "content": "unrelated previous turn marker"})
		f.complete(t, task, output)
		return task
	}
	issue := f.fx.Issue(t, "Current request", testutil.Cols{"project_id": f.project})
	cols["issue_id"] = issue
	cols["trigger_comment_id"] = f.fx.Comment(t, issue, text)
	task := f.fx.Task(t, f.agent, cols)
	f.complete(t, task, output)
	return task
}
func (f extractFixture) pin(t *testing.T, id, project string) {
	t.Helper()
	f.fx.Exec(t, "UPDATE agent_task_queue SET dispatched_at=coalesce(dispatched_at,clock_timestamp()) WHERE id=$1", id)
	var generation pgtype.Timestamptz
	if err := f.h.Store.Pool.QueryRow(context.Background(), "SELECT dispatched_at FROM agent_task_queue WHERE id=$1", id).Scan(&generation); err != nil {
		t.Fatal(err)
	}
	var provider string
	f.fx.QueryRow(t, "SELECT provider FROM agent_runtime WHERE id=$1", f.rt).Scan(&provider)
	var input string
	f.fx.QueryRow(t, `SELECT COALESCE((SELECT string_agg(cm.content,E'\n\n' ORDER BY cm.created_at,cm.id) FROM chat_message cm WHERE cm.task_id=t.chat_input_task_id AND cm.role='user'), (SELECT c.content FROM comment c WHERE c.id=t.trigger_comment_id), (SELECT i.title FROM issue i WHERE i.id=t.issue_id),'') FROM agent_task_queue t WHERE t.id=$1`, id).Scan(&input)
	if err := f.h.Store.PinMemoryExtraction(context.Background(), id, f.rt, f.daemon, f.a.UserID, generation, protocol.MemoryExtractionOrigin{OwnerInputDigest: Digest([]byte(input)), Route: strings.Repeat("a", 64), DaemonID: f.daemon, Provider: provider, ProjectID: project}); err != nil {
		t.Fatal(err)
	}
}
func (f extractFixture) complete(t *testing.T, id, output string) {
	t.Helper()
	var project string
	if err := f.h.Store.Pool.QueryRow(context.Background(), `SELECT coalesce(coalesce(i.project_id,cs.project_id)::text,'') FROM agent_task_queue t LEFT JOIN issue i ON t.issue_id=i.id LEFT JOIN chat_session cs ON t.chat_session_id=cs.id WHERE t.id=$1`, id).Scan(&project); err != nil {
		t.Fatal(err)
	}
	f.pin(t, id, project)
	raw, _ := json.Marshal(map[string]string{"output": output, "reasoning": "hidden nonpublic material"})
	f.fx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now(),result=$2 WHERE id=$1", id, string(raw))
}
func (f extractFixture) claim(t *testing.T, id string) *protocol.MemoryExtractionCommand {
	t.Helper()
	c, e := f.h.Store.ClaimMemoryExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func (f extractFixture) report(t *testing.T, id string, r protocol.MemoryExtractionReport) {
	t.Helper()
	if err := f.h.Store.ReportMemoryExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id, r); err != nil {
		t.Fatal(err)
	}
}
func (f extractFixture) memories(t *testing.T) []Memory {
	t.Helper()
	m, e := listMemoryScope(context.Background(), f.h.Queries, f.a, memoryScope{Kind: "agent", ID: f.agent, Owner: f.a.UserID})
	if e != nil {
		t.Fatal(e)
	}
	return m
}
func TestMemoryExtractionIndependentOwnerTurnsAndIdempotence(t *testing.T) {
	f := newExtractFixture(t)
	ctx := context.Background()
	const rule = "今后每次在本项目发布前，必须先运行 smoke 验证并保留结果。"
	const outcome = "The executable returned zero after the smoke check."
	id := f.task(t, true, rule, outcome)
	ids, e := f.h.Store.MemoryExtractionPending(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, "")
	if e != nil || len(ids) != 1 || ids[0] != id {
		t.Fatal("pending", ids, e)
	}
	if _, e = f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, NewID(), f.rt, f.daemon, id); e == nil {
		t.Fatal("foreign owner claimed")
	}
	if _, e = f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, "", id); e == nil {
		t.Fatal("missing daemon claimed")
	}
	c := f.claim(t, id)
	if c.Route != strings.Repeat("a", 64) || !strings.Contains(c.Source, rule) || strings.Contains(c.Source, "unrelated previous") || strings.Contains(c.Source, "hidden nonpublic") {
		t.Fatal("incorrect source")
	}
	if _, e = f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id); e == nil {
		t.Fatal("duplicate lease")
	}
	report := protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Release rule", Content: "Invented additional requirements", Evidence: rule}, {Title: "Smoke check", Content: "The previous run passed.", Evidence: outcome}, {Title: "Unfounded", Content: "Never store this", Evidence: "Invented evidence."}}}
	f.report(t, id, report)
	f.report(t, id, report)
	rows := f.memories(t)
	if len(rows) != 1 {
		t.Fatalf("got %d memories", len(rows))
	}
	var active string
	for _, m := range rows {
		if m.ProjectID != f.project || m.SourceTaskID != id || m.SourceEvidence == "" {
			t.Fatalf("lost trace: %+v", m)
		}
		switch m.Status {
		case "active":
			active = m.ID
			if m.Content != rule {
				t.Fatal("model paraphrase activated")
			}
		default:
			t.Fatalf("background extraction saved %s", m.Status)
		}
	}
	if active == "" {
		t.Fatal("wrong promotion states")
	}
	f.fx.Exec(t, "UPDATE seeyon_agent_memory SET deleted=true WHERE id=$1", active)
	id = f.task(t, false, rule, outcome)
	c = f.claim(t, id)
	if !strings.Contains(c.Source, rule) {
		t.Fatal("owner issue comment missing")
	}
	report.ClaimToken = c.ClaimToken
	f.report(t, id, report)
	if rows = f.memories(t); len(rows) != 0 {
		t.Fatal("recreated deleted or duplicated previously sourced candidate")
	}
}
func TestMemoryExtractionScopeRetriesAndNoSignal(t *testing.T) {
	f := newExtractFixture(t)
	ctx := context.Background()
	id := f.task(t, true, "Current request", "done")
	c := f.claim(t, id)
	r := protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, ErrorCode: "model_failed"}
	f.report(t, id, r)
	f.report(t, id, r)
	for i := 0; i < 2; i++ {
		f.fx.Exec(t, "UPDATE seeyon_agent_memory_extraction SET available_at=$2 WHERE task_id=$1", id, time.Now().Add(-time.Second))
		c = f.claim(t, id)
		r.ClaimToken = c.ClaimToken
		f.report(t, id, r)
	}
	var status string
	if e := f.h.Store.Pool.QueryRow(ctx, "SELECT status FROM seeyon_agent_memory_extraction WHERE task_id=$1", id).Scan(&status); e != nil || status != "failed" {
		t.Fatal(status, e)
	}
	id = f.task(t, true, "Hello", "Hello")
	c = f.claim(t, id)
	f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken})
	if n := len(f.memories(t)); n != 0 {
		t.Fatal(n)
	}
	id = f.task(t, true, "<think>internal details</think>", "password=secret-value-12345")
	if _, e := f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id); e == nil {
		t.Fatal("unsafe evidence dispatched")
	}
	f.fx.Exec(t, "UPDATE agent SET custom_env=$2 WHERE id=$1", f.agent, `{"ANTHROPIC_BASE_URL":"https://other.example.test"}`)
	id = f.task(t, false, "from another gateway", "test")
	if _, e := f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id); e == nil {
		t.Fatal("used mismatched model environment")
	}
}

func TestMemoryExtractionRouteScopeAndRecovery(t *testing.T) {
	f := newExtractFixture(t)
	ctx := context.Background()
	id := f.task(t, true, "A direct request", "The terminal outcome.")
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{memory_extraction_route}',to_jsonb($2::text)) WHERE id=$1`, f.rt, strings.Repeat("b", 64))
	if ids, e := f.h.Store.MemoryExtractionPending(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon); e != nil || len(ids) > 0 {
		t.Fatal("route change advertised old job", ids, e)
	}
	if _, e := f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id); e == nil {
		t.Fatal("disclosed source across gateway switch")
	}
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{memory_extraction_route}',to_jsonb($2::text)) WHERE id=$1`, f.rt, strings.Repeat("a", 64))
	c := f.claim(t, id)
	preempted := protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, ErrorCode: "preempted"}
	f.report(t, id, preempted)
	f.report(t, id, preempted)
	f.fx.Exec(t, "UPDATE seeyon_agent_memory_extraction SET available_at=$2 WHERE task_id=$1", id, time.Now().Add(-time.Second))
	c = f.claim(t, id)
	f.fx.Exec(t, "UPDATE seeyon_agent_memory_extraction SET available_at=$2 WHERE task_id=$1", id, time.Now().Add(-time.Second))
	if e := f.h.Store.ReportMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken}); e == nil {
		t.Fatal("expired report accepted")
	}
	c2 := f.claim(t, id)
	if c2.ClaimToken == c.ClaimToken {
		t.Fatal("reclaimed same token")
	}
	f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: c2.ClaimToken, ErrorCode: "route_changed"})
	id = f.task(t, false, "test", "done")
	c = f.claim(t, id)
	f.fx.Exec(t, `UPDATE agent SET owner_id=NULL WHERE id=$1`, f.agent)
	if err := f.h.Store.ReportMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken}); err == nil {
		t.Fatal("revoked owner report accepted")
	}
}

func TestMemoryExtractionSkipsInheritedOriginatorAndForeignComment(t *testing.T) {
	f := newExtractFixture(t)
	ctx := context.Background()
	issue := f.fx.Issue(t, "Owner issue")
	task := f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "issue_id": issue, "workspace_id": f.a.WorkspaceID, "originator_user_id": f.a.UserID, "originator_source": "delegation", "accountable_user_id": f.a.UserID})
	f.complete(t, task, "The agent's own final answer")
	var n int
	if e := f.h.Store.Pool.QueryRow(ctx, "SELECT count(*) FROM seeyon_agent_memory_extraction WHERE task_id=$1", task).Scan(&n); e != nil || n != 0 {
		t.Fatal("indirect run enrolled", n, e)
	}
	other := f.fx.User(t, "Another member", "extract-"+NewID()+"@example.test")
	comment := f.fx.Comment(t, issue, "Another person's request", testutil.Cols{"author_id": other})
	task = f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "issue_id": issue, "trigger_comment_id": comment, "workspace_id": f.a.WorkspaceID, "originator_user_id": f.a.UserID, "originator_source": "direct_human", "accountable_user_id": f.a.UserID})
	f.complete(t, task, "The agent's own final answer")
	if _, e := f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, task); e == nil {
		t.Fatal("source without owner input disclosed")
	}
}

func TestReviewedOwnerFactSkipsConflictsAndUnverifiedClaims(t *testing.T) {
	f := newExtractFixture(t)
	const fact = "退货审批按签收日计算七天，原下单日不参与判断。"
	const topic = "退货审批期限"
	submit := func(input, quote, title string, reviewed bool) {
		t.Helper()
		id := f.task(t, true, input, "Completed.")
		cmd := f.claim(t, id)
		f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Reviewed: reviewed, Title: title, Content: quote, Evidence: quote}}})
	}
	submit(fact, fact, topic, false)
	const fallback = "没有可核实的内部口径时为对应分支返回 UNKNOWN，不猜测内部队列名。"
	submit(fallback, fallback, "答题约定", true)
	submit("请验证退货期限是否为七天？", "退货期限是否为七天", topic, true)
	submit("临时帮我检查一下", "Completed.", "模型结论", true)
	if len(f.memories(t)) != 0 {
		t.Fatal("unsupported material promoted")
	}
	submit(fact, fact, topic, true)
	changed := "退货审批改按原下单日计算三天。"
	submit(changed, changed, topic, true)
	rows := f.memories(t)
	if len(rows) != 1 || rows[0].Status != "active" || rows[0].Content != fact {
		t.Fatal("conflict should be skipped", rows)
	}
	const otherActivity = "换货审批改按原下单日计算三天。"
	submit(otherActivity, otherActivity, topic, true)
	const otherBasis = "退货审批改按商品重量计算运费。"
	submit(otherBasis, otherBasis, topic, true)
	if rows := f.memories(t); len(rows) != 3 {
		t.Fatal("independent rules with the same title should be retained", rows)
	}
}

func TestGoTestEvidenceOnlyNamesAndResultReachModel(t *testing.T) {
	f := newExtractFixture(t)
	const name = "TestRefundReceiptDeadline"
	const quote = name + " passed."
	id := f.task(t, true, "检查退货业务的回归入口。", quote)
	seq := 0
	add := func(call, command, output string, truncated bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"command": command, "description": "private-input-marker"})
		seq++
		f.fx.Insert(t, "task_message", testutil.Cols{"task_id": id, "seq": seq, "type": "tool_use", "tool": "Bash", "call_id": call, "input": string(raw)})
		seq++
		f.fx.Insert(t, "task_message", testutil.Cols{"task_id": id, "seq": seq, "type": "tool_result", "tool": "Bash", "call_id": call, "output": output, "output_truncated": truncated})
	}
	out := strings.Join([]string{
		`{"Time":"2026-11-28T00:00:00Z","Action":"start","Package":"private-package-marker"}`,
		`{"Action":"run","Package":"private-package-marker","Test":"TestRefundReceiptDeadline"}`,
		`{"Action":"output","Package":"private-package-marker","Test":"TestRefundReceiptDeadline","Output":"private-output-marker"}`,
		`{"Action":"pass","Package":"private-package-marker","Test":"TestRefundReceiptDeadline"}`,
		`{"Action":"pass","Package":"private-package-marker"}`}, "\n")
	// Claude SDK supplies serialized content strings; Codex supplies aggregated raw text.
	encoded, _ := json.Marshal(out)
	add("call-1", "go test -json -count=1 -run "+name+" .", string(encoded), false)
	add("call-2", "echo format ; go test -json -count=1 .", out, false)
	c := f.claim(t, id)
	var source extractionSource
	if json.Unmarshal([]byte(c.Source), &source) != nil || len(source.Tests) != 1 || source.Tests[0].Case != name || source.Tests[0].Outcome != "pass" || strings.Contains(c.Source, "private-") {
		t.Fatal("unexpected test projection", c.Source)
	}
	f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Refund window", Content: "A passing test proves every refund is accepted forever", Evidence: quote, Reviewed: true}}})
	rows := f.memories(t)
	if len(rows) != 1 || rows[0].Status != "active" || !strings.Contains(rows[0].Content, name) || strings.Contains(rows[0].Content, "forever") {
		t.Fatal("test result was generalized", rows)
	}
	failed := strings.ReplaceAll(out, `"Action":"pass"`, `"Action":"fail"`)
	if signals := extractionChecks([]db.SeeyonExtractionTestCallsRow{{Command: "go test -json -count=1 .", Output: out}, {Command: "go test -json -count=1 .", Output: failed}}, quote); len(signals) != 0 {
		t.Fatal("conflicting test signals", signals)
	}
	for _, cmd := range []string{"go test -json -count=1 . && echo hi", "go test -json -count=1 .\ngo test", "go test -json -count=1 -exec bash", "go test -json -count=1 . >stdout", "go test -json ."} {
		if extractionGoTest(cmd) {
			t.Fatal("unsafe or cached command", cmd)
		}
	}
	if caseSignals(strings.Replace(out, `"Action":"run"`, `"Action":"output"`, 1)) != nil || caseSignals(strings.TrimSuffix(out, `{"Action":"pass","Package":"private-package-marker"}`)) != nil {
		t.Fatal("unfinished or unpaired event accepted")
	}
}

func TestReviewedEvidenceAgainstNativeFinalAndMixedOwnerMessage(t *testing.T) {
	const name = "TestRefundReceiptDeadline"
	const rule = "本公司的冷藏即食商品签收后 37 小时内（含边界）退货统一派至冷链专用队列，超窗一律派至人工复核。"
	input := "请修复现有 Go 仓库。" + rule + "修正后是否能通过专项回归？"
	if !groundedOwnerFact(input, rule) {
		t.Fatal("separate complete owner rule was masked by a request and question")
	}
	for _, unsafe := range []string{"请讨论以下未批准的草案。" + rule, "举例说明：\n" + rule, strings.TrimSuffix(rule, "。") + "？"} {
		if groundedOwnerFact(unsafe, strings.TrimSuffix(rule, "。")) {
			t.Fatal("question or hypothetical accepted")
		}
	}
	// Real Claude wording and SDK Markdown observed in the isolated acceptance task.
	final := "已单独运行 `go test -json -count=1 -run TestRefundReceiptDeadline .`，`TestRefundReceiptDeadline` **通过**。"
	checks := []extractionCheck{{Case: name, Runner: "go test", Outcome: "pass"}}
	if _, ok := verifiedTestMemory(final, checks); !ok {
		t.Fatal("native Markdown test assertion not recognized")
	}
	for _, text := range []string{"如果 `TestRefundReceiptDeadline` **通过**？", "如果 TestRefundReceiptDeadline 通过，则继续。", "TestRefundReceiptDeadline 通过率仍然未知。", "`TestRefundReceiptDeadline` **未通过**。", "TestRefundReceiptDeadlineOther passed.", "go test -run TestRefundReceiptDeadline ."} {
		if _, ok := verifiedTestMemory(text, checks); ok {
			t.Fatal("unverified test outcome accepted", text)
		}
	}
}

func TestExtractionDistinguishesAnswerFallbackFromBusinessFallback(t *testing.T) {
	for _, tc := range []struct {
		text string
		keep bool
	}{
		{"没有可核实的内部口径时为对应分支返回 UNKNOWN，不猜测内部队列名。", false},
		{"Without reliable evidence, reply UNCONFIRMED.", false},
		{"运单缺少签收时间时，仓储服务必须返回 MANUAL-REVIEW。", true},
		{"没有可核实的签收凭证时，仓储 API 返回待复核状态。", true},
		{"When a parcel has no receipt timestamp, routing returns MANUAL-REVIEW.", true},
	} {
		if got := groundedOwnerFact(tc.text, tc.text); got != tc.keep {
			t.Errorf("keep %q: got %t", tc.text, got)
		}
	}
}

func TestMemoryExtractionOnlyTheActualLaunchCanEnroll(t *testing.T) {
	f := newExtractFixture(t)
	issue := f.fx.Issue(t, "Example issue", testutil.Cols{"project_id": f.project})
	create := func() string {
		return f.fx.Task(t, f.agent, testutil.Cols{"status": "running", "dispatched_at": time.Now().UTC(), "runtime_id": f.rt, "originator_user_id": f.a.UserID, "originator_source": "direct_human", "accountable_user_id": f.a.UserID, "issue_id": issue})
	}
	finish := func(id string) {
		f.fx.Exec(t, `UPDATE agent_task_queue SET status='completed', result='{"output":"Done"}' WHERE id=$1`, id)
	}
	notDisclosed := func(id string) {
		t.Helper()
		var readers int
		// The old server reads this original view name while its app is replaced.
		if e := f.h.Store.Pool.QueryRow(context.Background(), "SELECT count(*) FROM seeyon_memory_extraction_source WHERE task_id=$1", id).Scan(&readers); e != nil || readers != 0 {
			t.Fatalf("old server saw the source: %d %v", readers, e)
		}
		if got, e := f.h.Store.ClaimMemoryExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id); e == nil || got != nil {
			t.Fatal("disclosed unproven source")
		}
	}
	legacy := create()
	finish(legacy)
	notDisclosed(legacy)
	rebound := create()
	f.pin(t, rebound, f.project)
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{memory_extraction_route}',to_jsonb($2::text)) WHERE id=$1`, f.rt, strings.Repeat("b", 64))
	finish(rebound)
	notDisclosed(rebound)
}

func TestMemoryExtractionRespectsInstallationDefaultProject(t *testing.T) {
	f := newExtractFixture(t)
	op := f.fx.Insert(t, "seeyon_agent_operation", testutil.Cols{"id": NewID(), "workspace_id": f.a.WorkspaceID, "owner_id": f.a.UserID, "request_key": NewID(), "kind": "install", "state": "completed", "data": `{"selection":{"project_id":"` + f.project + `"}}`})
	f.fx.InsertNoID(t, "seeyon_agent_installation", testutil.Cols{"agent_id": f.agent, "workspace_id": f.a.WorkspaceID, "owner_id": f.a.UserID,
		"operation_id": op, "release_id": NewID(), "runtime_id": f.rt, "daemon_id": f.daemon, "local_root": "/fixture/project", "package_sha256": strings.Repeat("a", 64)}, "agent_id=$1", f.agent)
	issue := f.fx.Issue(t, "Owner issue without a project")
	task := f.fx.Task(t, f.agent, testutil.Cols{"issue_id": issue, "runtime_id": f.rt, "originator_user_id": f.a.UserID, "originator_source": "direct_human", "accountable_user_id": f.a.UserID, "status": "running"})
	f.pin(t, task, f.project)
	f.fx.Exec(t, `UPDATE agent_task_queue SET status='completed',result='{"output":"Done"}' WHERE id=$1`, task)
	cmd := f.claim(t, task)
	if cmd.TaskID != task {
		t.Fatal("valid default project was skipped")
	}
	var project string
	f.fx.QueryRow(t, `SELECT pinned_project_id::text FROM seeyon_memory_extraction_source WHERE task_id=$1`, task).Scan(&project)
	if project != f.project {
		t.Fatalf("unexpected project: %q", project)
	}
	f.fx.Exec(t, `UPDATE seeyon_agent_operation SET data=jsonb_set(data,'{selection,project_id}',to_jsonb(''::text)) WHERE id=$1`, op)
	if e := f.h.Store.ReportMemoryExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, task, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken}); e == nil {
		t.Fatal("continued after losing the installed project binding")
	}
}

func TestBackgroundExtractionQuotaDeferralsSurviveRetryBudget(t *testing.T) {
	f := newExtractFixture(t)
	f.fx.Exec(t, "UPDATE agent_runtime SET provider='pi' WHERE id=$1", f.rt)
	task := f.task(t, false, "运行态日志到期后需要重新开启。", "已确认。")
	f.fx.Exec(t, "UPDATE seeyon_agent_memory_extraction SET created_at=now()-interval '32 days',updated_at=now()-interval '31 days' WHERE task_id=$1", task)
	if _, err := f.h.Queries.SeeyonPruneExtractions(context.Background()); err != nil {
		t.Fatal(err)
	}
	for range maxExtractionAttempts + 1 {
		cmd := f.claim(t, task)
		if !cmd.QuotaBackoff {
			t.Fatal("missing quota negotiation")
		}
		report := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, ErrorCode: "quota_deferred", RetryAfterSeconds: 600}
		f.report(t, task, report)
		f.report(t, task, report)
		var waiting bool
		f.fx.QueryRow(t, "SELECT status='retry' AND attempts=0 AND available_at > now()+interval '9 minutes' FROM seeyon_agent_memory_extraction WHERE task_id=$1", task).Scan(&waiting)
		if !waiting {
			t.Fatal("deferred job lost its retry budget or delay")
		}
		f.fx.Exec(t, "UPDATE seeyon_agent_memory_extraction SET available_at=now() WHERE task_id=$1", task)
	}
	cmd := f.claim(t, task)
	f.report(t, task, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken})
}
