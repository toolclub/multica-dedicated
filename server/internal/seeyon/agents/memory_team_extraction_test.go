package agents

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestTeamIssueExperienceLifecycle(t *testing.T) {
	f := newExtractFixture(t)
	ctx := context.Background()
	colleague := f.fx.User(t, "Colleague", NewID()+"@example.test")
	f.fx.Member(t, f.a.WorkspaceID, colleague, "member")
	f.fx.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", f.agent)
	grant := func(kind, id string) {
		f.fx.Exec(t, "INSERT INTO agent_invocation_target(agent_id,target_type,target_id) VALUES($1,$2,$3)", f.agent, kind, id)
	}
	revoke := func() { f.fx.Exec(t, "DELETE FROM agent_invocation_target WHERE agent_id=$1", f.agent) }
	t.Cleanup(revoke)
	issue := f.fx.Issue(t, "Team returns", testutil.Cols{"project_id": f.project})
	run := func(text string) string {
		c := f.fx.Comment(t, issue, text, testutil.Cols{"author_id": colleague})
		row, err := f.h.Queries.CreateAgentTask(ctx, db.CreateAgentTaskParams{AgentID: memoryUUID(f.agent), RuntimeID: memoryUUID(f.rt), IssueID: memoryUUID(issue), OriginatorUserID: memoryUUID(colleague), AccountableUserID: memoryUUID(colleague), OriginatorSource: pgtype.Text{String: "direct_human", Valid: true}, TriggerEvidenceKind: pgtype.Text{String: "comment", Valid: true}, TriggerCommentID: memoryUUID(c), TriggerEvidenceRefID: memoryUUID(c)})
		if err != nil {
			t.Fatal(err)
		}
		id := row.ID.String()
		f.fx.Cleanup(t, "DELETE FROM agent_task_queue WHERE id=$1", id)
		f.fx.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", id)
		other := f
		other.a.UserID = colleague
		other.complete(t, id, "Completed.")
		return id
	}
	const first = "今后澄江仓工装尺寸偏差满 17 毫米必须送青藤复检台。"
	const second = "今后澄江仓工装尺寸偏差满 19 毫米必须送青藤复检台。"
	denied := run(first)
	if _, err := f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, denied); err == nil {
		t.Fatal("unlisted member enrolled")
	}
	grant("member", colleague)
	firstRun := run(first)
	claim := f.claim(t, firstRun)
	report := func(id string, c *protocol.MemoryExtractionCommand, text string) {
		f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Returns", Content: text, Evidence: text, Reviewed: true}}})
	}
	report(firstRun, claim, first)
	report(firstRun, claim, first)
	rows := f.memories(t)
	if len(rows) != 1 || rows[0].SourceBasis != contributorStatementBasis || rows[0].SourceTaskID != firstRun || rows[0].LoadMode != "on_demand" {
		t.Fatalf("wrong initial record: %+v", rows)
	}
	memID := rows[0].ID
	var actor string
	f.fx.QueryRow(t, "SELECT actor_id::text FROM seeyon_agent_memory_event WHERE memory_id=$1", memID).Scan(&actor)
	if actor != colleague {
		t.Fatal("wrong contributor in audit")
	}
	// Simulate a pre-upgrade row with no stored lineage. Its source task is still available.
	f.fx.Exec(t, "UPDATE seeyon_agent_memory SET data=data-'source_lineage'-'source_observed' WHERE id=$1", memID)
	revoke()
	grant("workspace", f.a.WorkspaceID)
	late := run(first)
	oldClaim := f.claim(t, late)
	latest := run(second)
	report(latest, f.claim(t, latest), second)
	report(late, oldClaim, first)
	rows = f.memories(t)
	if len(rows) != 1 || rows[0].ID != memID || rows[0].Content != second {
		t.Fatalf("late result overwrote latest entry: %+v", rows)
	}
	otherActivity := "今后榕湾仓工装尺寸偏差满 17 毫米必须送青藤复检台。"
	other := run(otherActivity)
	report(other, f.claim(t, other), otherActivity)
	if len(f.memories(t)) != 2 {
		t.Fatal("same model title incorrectly combined two activities")
	}
	blocked := run(first)
	c := f.claim(t, blocked)
	revoke()
	err := f.h.Store.ReportMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, blocked, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Returns", Content: first, Evidence: first, Reviewed: true}}})
	if err == nil {
		t.Fatal("revoked member could save")
	}
	grant("member", colleague)
	f.fx.Exec(t, "UPDATE seeyon_agent_memory SET data=data || '{\"manually_edited\":true,\"content\":\"Curated\"}'::jsonb WHERE id=$1", memID)
	update := run(first)
	report(update, f.claim(t, update), first)
	f.fx.Exec(t, "UPDATE seeyon_agent_memory SET updated_at=now()-interval '95 days',last_used_at=now()-interval '94 days' WHERE scope_id=$1", f.agent)
	_, err = f.h.Queries.SeeyonPruneColdExperiences(ctx, pgtype.Timestamptz{Time: time.Now().Add(-90 * 24 * time.Hour), Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	rows = f.memories(t)
	if len(rows) != 1 || rows[0].ID != memID || rows[0].Content != "Curated" {
		t.Fatalf("retention did not preserve manual change: %+v", rows)
	}
}

func TestAutomaticExperienceReadsExtendRetention(t *testing.T) {
	f := newExtractFixture(t)
	ctx := context.Background()
	for _, rule := range []string{"今后每次在河谷仓封箱，必须先校准皮尺。", "今后每次在杨柳仓换签，必须先登记重量。"} {
		id := f.task(t, true, rule, "检查完成。")
		cmd := f.claim(t, id)
		f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Checks", Content: rule, Evidence: rule, Reviewed: true}}})
	}
	rows := f.memories(t)
	if len(rows) != 2 {
		t.Fatalf("expected two experiences, got %d", len(rows))
	}
	now := time.Now()
	f.fx.Exec(t, "UPDATE seeyon_agent_memory SET last_used_at=$2,updated_at=$2 WHERE scope_id=$1", f.agent, now.Add(-100*24*time.Hour))
	task := f.fx.Task(t, f.agent, testutil.Cols{"status": "running", "runtime_id": f.rt, "originator_user_id": f.a.UserID, "accountable_user_id": f.a.UserID})
	f.fx.Cleanup(t, "DELETE FROM seeyon_agent_memory_delivery WHERE task_id=$1", task)
	b, err := f.h.Store.MemoryDelivery(ctx, f.a.WorkspaceID, f.agent, f.a.UserID, f.a.UserID, task, f.project, "chat", "帮我核对。", "", true)
	if err != nil || len(b.Entries) != 2 || b.Entries[0].Selected || b.Entries[1].Selected {
		t.Fatal("expected two indexed-only experiences", err)
	}
	f.fx.Exec(t, "UPDATE seeyon_agent_memory_delivery SET created_at=$2,delivered_at=$2 WHERE task_id=$1", task, now.Add(-time.Hour))
	input := map[string]string{"filePath": "/run/memory/experiences/" + rows[0].ID + ".md"}
	raw, _ := json.Marshal(input)
	f.fx.Insert(t, "task_message", testutil.Cols{"task_id": task, "seq": 5, "type": "tool_use", "tool": "Read", "input": string(raw)})
	// A currently running task may already have opened its evidence.
	if _, err = f.h.Store.PruneMemory(ctx, now); err != nil {
		t.Fatal(err)
	}
	saved := f.memories(t)
	if len(saved) != 1 || saved[0].ID != rows[0].ID {
		t.Fatal("active read was pruned or the unused index entry survived", saved)
	}
	f.fx.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=$2 WHERE id=$1", task, now.Add(-30*time.Minute))
	if _, err = f.h.Store.PruneMemory(ctx, now); err != nil {
		t.Fatal(err)
	}
	var refreshed bool
	f.fx.QueryRow(t, "SELECT last_used_at=$2 FROM seeyon_agent_memory WHERE id=$1", rows[0].ID, now.Add(-30*time.Minute)).Scan(&refreshed)
	if !refreshed {
		t.Fatal("detail reference did not refresh retention")
	}
}

func TestAutomaticOverflowUsesProgressiveIndex(t *testing.T) {
	f := newExtractFixture(t)
	f.fx.Exec(t, `INSERT INTO seeyon_agent_memory(id,workspace_id,scope,scope_id,data,checksum)
 SELECT id,$1::uuid,'agent',$2::uuid,jsonb_build_object('id',id,'agent_id',$2::text,'scope','agent','kind','experience','status','active',
 'title','Existing','content','Existing','load_mode','on_demand','updated_by',$3::text),'fixture'
 FROM (SELECT gen_random_uuid() AS id FROM generate_series(1,100)) seed`, f.a.WorkspaceID, f.agent, f.a.UserID)
	const rule = "今后每次审批退货时，必须核对货主的签收回执。"
	id := f.task(t, true, rule, "Completed")
	c := f.claim(t, id)
	f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "审批回执", Content: rule, Evidence: rule, Reviewed: true}}})
	var auto Memory
	rows := f.memories(t)
	for _, m := range rows {
		if m.SourceTaskID == id {
			auto = m
			break
		}
	}
	if auto.Status != "active" {
		t.Fatal("verified experience was dropped at active limit", auto.Status)
	}
	task := f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "originator_user_id": f.a.UserID, "accountable_user_id": f.a.UserID})
	f.fx.Cleanup(t, "DELETE FROM seeyon_agent_memory_delivery WHERE task_id=$1", task)
	b, err := f.h.Store.MemoryDelivery(context.Background(), f.a.WorkspaceID, f.agent, f.a.UserID, f.a.UserID, task, f.project, "chat", "帮我看看。", "", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range b.Entries {
		if entry.ID == auto.ID && entry.LoadMode == "on_demand" && !entry.Selected {
			return
		}
	}
	t.Fatal("overflow experience missing from on-demand projection")
}

func TestCaseSensitiveRuleIdentity(t *testing.T) {
	e := db.SeeyonExtractionEvidenceRow{AuthorID: NewID(), ProjectID: NewID(), ThreadID: NewID()}
	first := automaticLineage(e, "规则编号: QA-15 活动 A 目的地=青藤台")
	if first == "" || first != automaticLineage(e, "规则编号: QA-15 活动 A 目的地=白石台") {
		t.Fatal("named rule revision not matched")
	}
	if first == automaticLineage(e, "规则编号: QA-15 活动 a 目的地=白石台") {
		t.Fatal("mixed scoped identifiers")
	}
	e.ThreadID = NewID()
	if first == automaticLineage(e, "规则编号: QA-15 活动 A 目的地=白石台") {
		t.Fatal("combined independent issues")
	}
}
