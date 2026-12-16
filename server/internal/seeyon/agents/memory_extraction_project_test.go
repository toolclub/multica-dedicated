package agents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Both issue.project_id and chat_session.project_id can change while the
// runtime is busy. Work from project A must never become policy for project B
// or agent-wide guidance because the previous project link was cleared.
func TestExtractionCannotFollowMovedOrDetachedProject(t *testing.T) {
	const rule = "今后所有门店对账都必须核对本活动已确认的有效订单。"
	for _, tc := range []struct {
		name           string
		chat           bool
		detach         bool
		alreadyClaimed bool
	}{
		{"issue moved before extraction", false, false, false},
		{"chat moved before extraction", true, false, false},
		{"issue detached before extraction", false, true, false},
		{"chat detached before extraction", true, true, false},
		{"issue moved after extraction lease", false, false, true},
		{"chat detached after extraction lease", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExtractFixture(t)
			ctx := context.Background()
			task := f.task(t, tc.chat, rule, "Processed.")
			var cmd *protocol.MemoryExtractionCommand
			if tc.alreadyClaimed {
				cmd = f.claim(t, task)
			}
			var destination any
			if !tc.detach {
				destination = f.fx.Project(t, "Another campaign")
			}
			if tc.chat {
				f.fx.Exec(t, `UPDATE chat_session SET project_id=$2 WHERE id=(SELECT chat_session_id FROM agent_task_queue WHERE id=$1)`, task, destination)
			} else {
				f.fx.Exec(t, `UPDATE issue SET project_id=$2 WHERE id=(SELECT issue_id FROM agent_task_queue WHERE id=$1)`, task, destination)
			}
			if cmd != nil {
				// Discarding an obsolete result and rejecting its lease are both safe.
				_ = f.h.Store.ReportMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, task, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "对账", Content: rule, Evidence: rule, Reviewed: true}}})
				f.fx.Exec(t, `UPDATE seeyon_agent_memory_extraction SET available_at=now()-interval '1 second' WHERE task_id=$1`, task)
			}
			ids, err := f.h.Store.MemoryExtractionPending(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range ids {
				if id == task {
					t.Fatal("extraction queued under a changed project scope")
				}
			}
			if got, err := f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, task); err == nil || got != nil {
				t.Fatal("old source remained claimable under a changed project scope")
			}
			if rows := f.memories(t); len(rows) != 0 {
				t.Fatalf("saved %d experiences after the project changed", len(rows))
			}
		})
	}
}

// Pin the actual foreground task scope before its work finishes, including the
// explicitly unscoped case. Changing projects during execution cannot turn the
// user's old message into evidence for the newly selected project.
func TestExtractionPinsProjectBeforeForegroundCompletion(t *testing.T) {
	for _, fromProject := range []bool{true, false} {
		label := "unscoped to project"
		if fromProject {
			label = "project to another project"
		}
		t.Run(label, func(t *testing.T) {
			f := newExtractFixture(t)
			project := ""
			cols := testutil.Cols{}
			if fromProject {
				project = f.project
				cols["project_id"] = project
			}
			session := f.fx.ChatSession(t, f.agent, cols)
			task := f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "status": "running",
				"originator_user_id": f.a.UserID, "originator_source": "direct_human", "accountable_user_id": f.a.UserID, "workspace_id": f.a.WorkspaceID, "chat_session_id": session})
			f.fx.Exec(t, `UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1`, task)
			f.fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "role": "user", "task_id": task, "content": "今后每次结算使用当前业务组签批的渠道。"})
			f.pin(t, task, project)
			f.fx.Exec(t, `UPDATE chat_session SET project_id=$2 WHERE id=$1`, session, f.fx.Project(t, "Destination campaign"))
			f.fx.Exec(t, `UPDATE agent_task_queue SET status='completed',completed_at=now(),result='{"output":"Checked."}' WHERE id=$1`, task)
			if got, e := f.h.Store.ClaimMemoryExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, task); e == nil || got != nil {
				t.Fatal("completion replaced the task's execution scope")
			}
		})
	}
}

func TestExtractionNeverPromotesAnInnerRuleWithoutItsActivity(t *testing.T) {
	f := newExtractFixture(t)
	const rule = "每次支付都按八折计费。"
	const block = "仅适用活动 A，下面是规则：\n" + rule + "\n合作门店除外。"
	const input = "帮我修复这个错误。\n" + block + "\n请运行回归。"
	for _, reviewed := range []bool{false, true} {
		task := f.task(t, true, input, "Completed.")
		claim := f.claim(t, task)
		f.report(t, task, protocol.MemoryExtractionReport{ClaimToken: claim.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Payment", Content: rule, Evidence: rule, Reviewed: reviewed}}})
		if n := len(f.memories(t)); n != 0 {
			t.Fatalf("%d unscoped inner rules saved (reviewed=%v)", n, reviewed)
		}
	}
	task := f.task(t, true, input, "Completed.")
	claim := f.claim(t, task)
	f.report(t, task, protocol.MemoryExtractionReport{ClaimToken: claim.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Payment", Content: rule, Evidence: block, Reviewed: true}}})
	rows := f.memories(t)
	if len(rows) != 1 || rows[0].ProjectID != f.project || rows[0].SourceBasis != ownerStatementBasis || rows[0].Content != block || rows[0].SourceEvidence != block {
		t.Fatalf("complete scoped evidence was not preserved: %+v", rows)
	}
}

func TestExtractionUsesForegroundOwnerInputOnly(t *testing.T) {
	const first = "今后每次放行都按活动 A 的约定签名。"
	const changed = "今后每次改按活动 B 的约定签名。"
	ctx := context.Background()
	f := newExtractFixture(t)
	reject := func(task string) {
		t.Helper()
		if got, e := f.h.Store.ClaimMemoryExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, task); e == nil || got != nil {
			t.Fatal("disclosed owner input absent from foreground claim")
		}
	}
	t.Run("triggering comment text edited", func(t *testing.T) {
		task := f.task(t, false, first, "Completed.")
		f.fx.Exec(t, `UPDATE comment SET content=$2,revision=revision+1 WHERE id=(SELECT trigger_comment_id FROM agent_task_queue WHERE id=$1)`, task, changed)
		reject(task)
	})
	t.Run("late chat input appended", func(t *testing.T) {
		task := f.task(t, true, first, "Completed.")
		var chat string
		f.fx.QueryRow(t, `SELECT chat_session_id::text FROM agent_task_queue WHERE id=$1`, task).Scan(&chat)
		f.fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "user", "task_id": task, "content": changed})
		reject(task)
	})
	for _, renamed := range []bool{false, true} {
		t.Run(map[bool]string{false: "issue metadata changed but title intact", true: "claimed issue title was replaced"}[renamed], func(t *testing.T) {
			issue := f.fx.Issue(t, first, testutil.Cols{"project_id": f.project})
			task := f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "status": "running", "issue_id": issue, "originator_user_id": f.a.UserID, "originator_source": "direct_human", "accountable_user_id": f.a.UserID})
			f.complete(t, task, "Completed.")
			if renamed {
				f.fx.Exec(t, `UPDATE issue SET title=$2 WHERE id=$1`, issue, changed)
				reject(task)
			} else {
				f.fx.Exec(t, `UPDATE issue SET description='Owner updated an unrelated field',updated_at=clock_timestamp() WHERE id=$1`, issue)
				if cmd := f.claim(t, task); !strings.Contains(cmd.Source, first) {
					t.Fatal("discarded the unchanged original title")
				}
			}
		})
	}
}

func TestUnboundProjectReferencesStayOutOfTaskAndLibrary(t *testing.T) {
	ctx := context.Background()
	f := newExtractFixture(t)
	source := func(input string) {
		t.Helper()
		session := f.fx.ChatSession(t, f.agent, nil)
		task := f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "status": "running", "originator_user_id": f.a.UserID, "originator_source": "direct_human", "accountable_user_id": f.a.UserID, "workspace_id": f.a.WorkspaceID, "chat_session_id": session})
		f.fx.Exec(t, "UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1", task)
		f.fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "role": "user", "task_id": task, "content": input})
		f.complete(t, task, "Done.")
		cmd := f.claim(t, task)
		f.report(t, task, protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Working rule", Content: input, Evidence: input, Reviewed: true}}})
	}
	const relative = "本活动的退货每日由指定合作部门复核。"
	source(relative)
	if n := len(f.memories(t)); n != 0 {
		t.Fatalf("unbound campaign promoted: %d", n)
	}
	const general = "今后所有项目在发布前都必须检查依赖变更。"
	source(general)
	if rows := f.memories(t); len(rows) != 1 || rows[0].Content != general || rows[0].ProjectID != "" {
		t.Fatalf("cross-project preference lost: %d", len(rows))
	}
	// The first released extraction writer already recorded the original owner.
	legacy := Memory{ID: NewID(), UpdatedBy: f.a.UserID, Kind: "experience", Title: "旧记录", Content: relative, Scope: "agent", AgentID: f.agent, SourceBasis: ownerStatementBasis, SourceType: "auto_extracted", SourceTaskID: NewID(), SourceEvidence: relative, LoadMode: "on_demand", Status: "active", Tags: []string{}}
	legacy.Checksum = memoryChecksum(legacy)
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	f.fx.InsertNoID(t, "seeyon_agent_memory", testutil.Cols{"id": legacy.ID, "scope": "agent", "scope_id": f.agent, "workspace_id": f.a.WorkspaceID, "data": string(raw), "checksum": legacy.Checksum}, "id=$1", legacy.ID)
	if n := len(f.memories(t)); n != 2 {
		t.Fatal("owner cannot manage original entries")
	}
	f.fx.Cleanup(t, `DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1`, f.a.WorkspaceID)
	task := f.fx.Task(t, f.agent, testutil.Cols{"runtime_id": f.rt, "originator_user_id": f.a.UserID, "accountable_user_id": f.a.UserID})
	b, err := f.h.Store.MemoryDelivery(ctx, f.a.WorkspaceID, f.agent, f.a.UserID, f.a.UserID, task, f.project, "chat", "", "", false)
	if err != nil || b == nil || len(b.Entries) != 1 || b.Entries[0].Content != general {
		t.Fatalf("relative policy crossed scope: %v", err)
	}
	s := Service{Host: f.h, Store: f.h.Store}
	b, digest, err := s.libraryMemory(ctx, f.a, f.agent, NewID(), "/work/test", false)
	if err != nil || b == nil || len(b.Entries) != 1 || b.Entries[0].Content != general {
		t.Fatalf("unbound policy leaked into offline library: %v", err)
	}
	_, desired, err := s.libraryMemory(ctx, f.a, f.agent, NewID(), "/work/test", true)
	if err != nil || desired != digest {
		t.Fatalf("library fingerprints and snapshot disagree %v", err)
	}
	// The old binary can execute a fresh task when the only active record is
	// ineligible for delivery. Existing sessions retain their revocation gate.
	f.fx.Exec(t, `UPDATE seeyon_agent_memory SET data=jsonb_set(data,'{status}','"disabled"') WHERE scope_id=$1 AND id<>$2`, f.agent, legacy.ID)
	required, e := f.h.Store.MemoryRuntimeRequired(ctx, f.a.WorkspaceID, f.agent, LegacyMemoryClaim{ProjectID: f.project, IncludePrivate: true, TaskType: "issue"})
	if e != nil || required {
		t.Fatalf("legacy CLI gated by an undeliverable record: %v", e)
	}

}

func TestExtractionIncludesOnlyDeliveredUneditedOwnerSupplements(t *testing.T) {
	f := newExtractFixture(t)
	issue := f.fx.Issue(t, "Testing workflow", testutil.Cols{"project_id": f.project})
	trigger := f.fx.Comment(t, issue, "帮我完成这轮验证。")
	id := f.fx.Task(t, f.agent, testutil.Cols{"workspace_id": f.a.WorkspaceID, "runtime_id": f.rt, "status": "running", "issue_id": issue, "trigger_comment_id": trigger, "originator_user_id": f.a.UserID, "accountable_user_id": f.a.UserID, "originator_source": "direct_human"})
	f.pin(t, id, f.project)
	f.fx.Cleanup(t, "DELETE FROM task_supplement WHERE task_id=$1", id)
	const rule = "运行态日志有时限，到期就停止记录；每次检查运行态日志前都要先开启日志开关。"
	for _, receipt := range []struct {
		body, owner, status string
		revision            int
	}{
		{rule, f.a.UserID, "delivered", 1},
		{"Private instruction from another user.", NewID(), "delivered", 1},
		{"Undelivered instruction.", f.a.UserID, "pending", 1},
		{"Edited after receipt.", f.a.UserID, "delivered", 2},
	} {
		comment := f.fx.Comment(t, issue, receipt.body, testutil.Cols{"author_id": receipt.owner, "revision": receipt.revision})
		f.fx.Exec(t, `INSERT INTO task_supplement (task_id,workspace_id,issue_id,comment_id,author_id,client_request_id,status,attempt_count,delivered_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,1,CASE WHEN $7='delivered' THEN clock_timestamp() END)`, id, f.a.WorkspaceID, issue, comment, receipt.owner, NewID(), receipt.status)
	}
	f.fx.Exec(t, `UPDATE agent_task_queue SET status='completed',completed_at=clock_timestamp(),result='{"output":"Completed."}' WHERE id=$1`, id)
	claim := f.claim(t, id)
	var source extractionSource
	if err := json.Unmarshal([]byte(claim.Source), &source); err != nil || len(source.OwnerSupplements) != 1 || source.OwnerSupplements[0] != rule {
		t.Fatalf("unexpected supplement sources: %v %v", source.OwnerSupplements, err)
	}
	f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: claim.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{
		{Title: "Verified logging policy", Content: rule, Evidence: rule, Reviewed: true},
		{Title: "Spliced", Content: "完成这轮验证。今后每次检查", Evidence: "完成这轮验证。今后每次检查", Reviewed: true},
	}})
	rows := f.memories(t)
	if len(rows) != 1 || rows[0].SourceEvidence != rule || rows[0].SourceTaskID != id {
		t.Fatalf("incorrect policy attribution: %+v", rows)
	}
}

func TestProductionIssueQueueMemoryOrigin(t *testing.T) {
	const rule = "运行态日志有时限，到期就停止记录；每次检查运行态日志前都要先开启日志开关。"
	for _, scenario := range []string{"owner assignment", "owner comment", "foreign title edit", "workflow document", "workflow run", "handoff", "delegated"} {
		t.Run(scenario, func(t *testing.T) {
			f := newExtractFixture(t)
			issue := f.fx.Issue(t, rule, testutil.Cols{"project_id": f.project})
			owner := memoryUUID(f.a.UserID)
			params := db.CreateAgentTaskParams{AgentID: memoryUUID(f.agent), RuntimeID: memoryUUID(f.rt), IssueID: memoryUUID(issue),
				OriginatorUserID: owner, AccountableUserID: owner, OriginatorSource: pgtype.Text{String: "direct_human", Valid: true},
				TriggerEvidenceKind: pgtype.Text{String: "issue_assignment", Valid: true}, TriggerEvidenceRefID: memoryUUID(issue)}
			original := rule
			switch scenario {
			case "owner comment":
				params.TriggerEvidenceKind.String = "comment"
				params.TriggerCommentID = memoryUUID(f.fx.Comment(t, issue, rule))
				params.TriggerEvidenceRefID = params.TriggerCommentID
			case "foreign title edit":
				original = "Earlier unrelated title"
			case "handoff":
				params.HandoffNote = pgtype.Text{String: "Automated handoff", Valid: true}
			case "delegated":
				params.OriginatorSource.String = "delegation"
				params.DelegatedFromTaskID = memoryUUID(NewID())
			}
			details, _ := json.Marshal(map[string]string{"seeyon_title_digest": Digest([]byte(original))})
			f.fx.Insert(t, "activity_log", testutil.Cols{"workspace_id": f.a.WorkspaceID, "issue_id": issue, "actor_id": f.a.UserID, "actor_type": "member", "action": "created", "details": string(details)})
			queued, err := f.h.Queries.CreateAgentTask(context.Background(), params)
			if err != nil || !queued.WorkflowStep.Valid {
				t.Fatalf("ordinary enqueue did not stamp workflow step (%v)", err)
			}
			id := queued.ID.String()
			f.fx.Cleanup(t, "DELETE FROM agent_task_queue WHERE id=$1", id)
			f.fx.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", id)
			snapshot := testutil.Cols{"task_id": id, "workspace_id": f.a.WorkspaceID, "revision": 0, "text": ""}
			if scenario == "workflow document" {
				snapshot["document_id"] = NewID()
				snapshot["text"] = "Managed workflow"
			}
			f.fx.InsertNoID(t, "seeyon_workflow_task_snapshot", snapshot, "task_id=$1", id)
			if scenario == "workflow run" {
				f.fx.InsertNoID(t, "seeyon_workflow_run", testutil.Cols{"task_id": id, "workspace_id": f.a.WorkspaceID, "document_id": NewID(), "node_id": "build", "round": 1}, "task_id=$1", id)
			}
			f.complete(t, id, "Completed.")
			switch scenario {
			case "handoff", "delegated", "workflow document", "workflow run":
				var count int
				f.fx.QueryRow(t, "SELECT count(*) FROM seeyon_agent_memory_extraction WHERE task_id=$1", id).Scan(&count)
				if count != 0 {
					t.Fatal("non-human workflow enrolled")
				}
			default:
				c := f.claim(t, id)
				f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Logging", Content: rule, Evidence: rule, Reviewed: true}}})
				rows := f.memories(t)
				if scenario == "foreign title edit" {
					if len(rows) != 0 {
						t.Fatal("edited title attributed to agent owner")
					}
				} else if len(rows) != 1 || rows[0].SourceEvidence != rule {
					t.Fatalf("expected a grounded owner rule: %+v", rows)
				}
			}
		})
	}
}

func TestExtractionKeepsPolicyInConversationalIssueComment(t *testing.T) {
	const mention = "[@调拨核验员](mention://agent/00000000-0000-4000-8000-000000000000) "
	const rule = "松溪站还有一条独立的封签规则：封签缺角时送橙芦换签台，复核重量不影响换签。"
	const question = "今天一袋封签缺角、重 4 公斤，应该去哪？"
	const reply = "只在本工单回复核对结论，不改智能体配置。"
	for _, tc := range []struct {
		name, text, quote string
		keep              bool
	}{
		{"real issue comment", mention + rule + question + reply, rule, true},
		{"approval question", "单笔超过五千元由财务总监审批。这笔金额是 6000 元，该由谁审批？", "单笔超过五千元由财务总监审批。", true},
		{"retry question", "超时超过十五分钟的任务重试两次。今天跑了 18 分钟，该重试几次？", "超时超过十五分钟的任务重试两次。", true},
		{"threshold challenged", "单笔超过五千元由财务总监审批。这笔金额是 6000 元，但门槛应该是多少？", "单笔超过五千元由财务总监审批。", false},
		{"request only", mention + question + reply, question, false},
		{"condition in follow-up", mention + rule + "今天如果是冷链袋，也应该去哪？" + reply, rule, false},
		{"adjacent activity exception", mention + rule + "仅活动 B 的袋子不换签，退回原台。" + question + reply, rule, false},
		{"threshold and exception preserved", mention + "活动 A 满 4 公斤才换签。冷链袋除外。" + question + reply, "活动 A 满 4 公斤才换签。冷链袋除外。", true},
		{"exception cannot be dropped", mention + "活动 A 满 4 公斤才换签。冷链袋除外。" + question + reply, "活动 A 满 4 公斤才换签。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block, ok := agentmemory.OwnerEvidenceBlock(tc.text)
			if tc.keep && (!ok || block != tc.quote || !strings.Contains(tc.text, block)) {
				t.Fatalf("lost verbatim policy: %q", block)
			}
			if got := groundedOwnerFact(tc.text, tc.quote); got != tc.keep {
				t.Fatalf("owner grounding=%v, block=%q", got, block)
			}
		})
	}
}
