package agents

import (
	"context"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (f extractFixture) memberChat(t *testing.T, member, input string) string {
	t.Helper()
	session := f.fx.ChatSession(t, f.agent, testutil.Cols{"creator_id": member, "project_id": f.project})
	id := f.fx.Task(t, f.agent, testutil.Cols{"workspace_id": f.a.WorkspaceID, "runtime_id": f.rt, "status": "running", "originator_user_id": member, "accountable_user_id": member, "originator_source": "direct_human", "chat_session_id": session})
	f.fx.Exec(t, "UPDATE agent_task_queue SET chat_input_task_id=id WHERE id=$1", id)
	f.fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": session, "role": "user", "task_id": id, "content": input})
	f.a.UserID = member
	f.complete(t, id, "private answer must not be sent for review")
	return id
}

func TestMemberChatExperience(t *testing.T) {
	f := newExtractFixture(t)
	member := f.fx.User(t, "Member", NewID()+"@example.test")
	f.fx.Member(t, f.a.WorkspaceID, member, "member")
	f.fx.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", f.agent)
	const rule = "青藤仓退货复检规定：外箱破损且重量偏差超过 17 克的包裹必须送雪松台复检。"
	deny := func(id string) {
		t.Helper()
		if _, err := f.h.Store.ClaimMemoryExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id); err == nil {
			t.Fatal("ineligible chat reached model")
		}
	}
	deny(f.memberChat(t, member, rule))
	f.fx.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": f.agent, "target_type": "workspace", "target_id": f.a.WorkspaceID}, "agent_id=$1", f.agent)
	for _, text := range []string{"我个人的安排必须保密。", "团队约定：联系 13812345678。", "团队约定：质检异常联系 138-1234-5678 处理。", "业务规则：联系 １３８ １２３４ ５６７８。", "团队约定：使用 a@example.test。", "目前什么进度？", "以后必须按这个数值吗？"} {
		deny(f.memberChat(t, member, text))
	}
	id := f.memberChat(t, member, rule)
	c := f.claim(t, id)
	if strings.Contains(c.Source, "private answer") || !strings.Contains(c.Source, rule) {
		t.Fatal("wrong shared chat evidence")
	}
	r := protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "青藤仓复检｜退货重量标准", Content: "rewrite", Evidence: rule, Reviewed: true}}}
	f.report(t, id, r)
	f.report(t, id, r)
	rows := f.memories(t)
	if len(rows) != 1 || rows[0].Content != rule || rows[0].SourceBasis != memberChatBasis || rows[0].ProjectID != f.project || rows[0].LoadMode != "on_demand" {
		t.Fatalf("bad contribution %+v", rows)
	}
	const ownerOnly = "今后内部演练必须采用专属校验标识。"
	ownerRun := f.task(t, true, ownerOnly, "Done")
	f.report(t, ownerRun, protocol.MemoryExtractionReport{ClaimToken: f.claim(t, ownerRun).ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "Owner-only", Content: ownerOnly, Evidence: ownerOnly, Reviewed: true}}})
	f.fx.Cleanup(t, "DELETE FROM seeyon_agent_memory_delivery WHERE workspace_id=$1", f.a.WorkspaceID)
	load := func(task, project string) int {
		t.Helper()
		b, err := f.h.Store.MemoryDelivery(context.Background(), f.a.WorkspaceID, f.agent, f.a.UserID, member, task, project, "chat", "退货怎么处理？", "", true)
		if err != nil {
			t.Fatal(err)
		}
		if b == nil {
			return 0
		}
		for _, e := range b.Entries {
			if e.Content != rule || e.Selected || e.LoadMode != "on_demand" {
				t.Fatal("unrelated or inline memory", e)
			}
		}
		return len(b.Entries)
	}
	next := f.memberChat(t, member, "退货怎么处理？")
	if load(next, f.project) != 1 || load(next, f.project) != 1 || load(f.memberChat(t, member, "其他项目"), NewID()) != 0 {
		t.Fatal("incorrect project delivery")
	}
	f.fx.Exec(t, "UPDATE agent_task_queue SET session_id='team-conversation' WHERE id=$1", next)
	for _, viewer := range []string{member, NewID(), ""} {
		unsafe, err := f.h.Store.UnsafeMemoryContinuation(context.Background(), f.a.WorkspaceID, f.a.WorkspaceID, f.agent, f.a.UserID, "team-conversation", "", viewer, false)
		if err != nil || unsafe != (viewer != member) {
			t.Fatalf("unsafe=%t, same member=%t, err=%v", unsafe, viewer == member, err)
		}
	}
	revoked := f.memberChat(t, member, rule)
	r.ClaimToken = f.claim(t, revoked).ClaimToken
	f.fx.Exec(t, "DELETE FROM agent_invocation_target WHERE agent_id=$1", f.agent)
	if load(next, f.project) != 0 {
		t.Fatal("revoked viewer retained frozen contribution")
	}
	if err := f.h.Store.ReportMemoryExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, revoked, r); err == nil {
		t.Fatal("revoked contributor admitted")
	}
}

const orderFinding = "订单重复提交的根因是 OrderWriter.saveOrder 跳过了 checkDuplicate 校验，修复后已通过回归验证。"

func (f extractFixture) codeTask(t *testing.T, read bool) string {
	t.Helper()
	id := f.task(t, true, "帮忙看下重复提交的问题。", orderFinding)
	if read {
		f.fx.Insert(t, "task_message", testutil.Cols{"task_id": id, "seq": 1, "type": "tool_use", "tool": "Read", "call_id": "r"})
		f.fx.Insert(t, "task_message", testutil.Cols{"task_id": id, "seq": 2, "type": "tool_result", "tool": "Read", "call_id": "r", "output_truncated": false, "output": "class OrderWriter { void saveOrder() { checkDuplicate(); } } // unrelated private output"})
	}
	return id
}

func TestCodeObservationRequiresSameRun(t *testing.T) {
	f := newExtractFixture(t)
	for _, read := range []bool{false, true} {
		id := f.codeTask(t, read)
		c := f.claim(t, id)
		if strings.Contains(c.Source, "unrelated private") || strings.Contains(c.Source, "project_observations") != read {
			t.Fatal("unexpected source")
		}
		f.report(t, id, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "订单提交｜检查去重逻辑", Evidence: orderFinding, Content: "untrusted rewrite", Reviewed: true}}})
		if !read && len(f.memories(t)) > 0 {
			t.Fatal("unverified answer saved")
		}
	}
	rows := f.memories(t)
	if len(rows) != 1 || rows[0].SourceBasis != codeFindingBasis || rows[0].Content != orderFinding {
		t.Fatal(rows)
	}
}

func (f extractFixture) nodeTask(t *testing.T) string {
	t.Helper()
	issue := f.fx.Issue(t, "排查订单提交", testutil.Cols{"project_id": f.project})
	id := f.fx.Task(t, f.agent, testutil.Cols{"workspace_id": f.a.WorkspaceID, "runtime_id": f.rt, "status": "running", "originator_user_id": f.a.UserID, "accountable_user_id": f.a.UserID, "originator_source": "direct_human", "issue_id": issue, "trigger_evidence_kind": "issue_assignment", "trigger_evidence_ref_id": issue})
	doc := NewID()
	f.fx.InsertNoID(t, "seeyon_workflow_run", testutil.Cols{"task_id": id, "workspace_id": f.a.WorkspaceID, "document_id": doc, "node_id": "build", "round": 1}, "task_id=$1", id)
	f.fx.InsertNoID(t, "seeyon_workflow_node", testutil.Cols{"workspace_id": f.a.WorkspaceID, "document_id": doc, "node_id": "build", "round": 1, "issue_id": issue, "run_id": id, "state": "running"}, "document_id=$1", doc)
	f.complete(t, id, orderFinding)
	return id
}

func TestAcceptedNodeExperience(t *testing.T) {
	f := newExtractFixture(t)
	for _, rework := range []bool{true, false} {
		id := f.nodeTask(t)
		if _, err := f.h.Store.ClaimMemoryExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id); err == nil {
			t.Fatal("review not complete")
		}
		var issue string
		f.fx.QueryRow(t, "SELECT issue_id::text FROM agent_task_queue WHERE id=$1", id).Scan(&issue)
		comment := f.fx.Comment(t, issue, "今后每次付款都要附上审批号。")
		f.fx.Cleanup(t, "DELETE FROM task_supplement WHERE task_id=$1", id)
		f.fx.Exec(t, `INSERT INTO task_supplement(task_id,workspace_id,issue_id,comment_id,author_id,client_request_id,status,attempt_count,created_at,delivered_at)
 SELECT id,workspace_id,issue_id,$2,originator_user_id,$3,'delivered',1,dispatched_at,completed_at FROM agent_task_queue WHERE id=$1`, id, comment, NewID())
		f.fx.Exec(t, "UPDATE seeyon_workflow_node SET state='accepted',accepted_run_id=run_id WHERE run_id=$1", id)
		c := f.claim(t, id)
		if strings.Contains(c.Source, "审批号") {
			t.Fatal("node acceptance included a separate supplement")
		}
		if rework {
			f.fx.Exec(t, "UPDATE seeyon_workflow_node SET state='running',round=round+1 WHERE run_id=$1", id)
		}
		err := f.h.Store.ReportMemoryExtraction(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, id, protocol.MemoryExtractionReport{ClaimToken: c.ClaimToken, Candidates: []protocol.MemoryExtractionCandidate{{Title: "订单提交｜排查重复写入", Content: orderFinding, Evidence: orderFinding, Reviewed: true}}})
		if (err != nil) != rework {
			t.Fatalf("rework=%t, report=%v", rework, err)
		}
		if rework && len(f.memories(t)) != 0 {
			t.Fatal("stale round saved")
		}
	}
	rows := f.memories(t)
	if len(rows) != 1 || rows[0].SourceBasis != acceptedFindingBasis || rows[0].Content != orderFinding {
		t.Fatal(rows)
	}
}

func TestMemberChatPendingChecksOnlyEligibleTasks(t *testing.T) {
	f := newExtractFixture(t)
	viewer := f.fx.User(t, "Contributor", NewID()+"@example.test")
	f.fx.Member(t, f.a.WorkspaceID, viewer, "member")
	f.fx.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", f.agent)
	f.fx.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": f.agent, "target_type": "member", "target_id": viewer}, "agent_id=$1", f.agent)
	pending := func(want string) {
		t.Helper()
		ids, err := f.h.Store.MemoryExtractionPending(context.Background(), f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon)
		if err != nil || strings.Join(ids, ",") != want {
			t.Fatalf("pending %v, want %q: %v", ids, want, err)
		}
	}
	pending("")
	first := f.memberChat(t, viewer, "Team convention: always verify return labels before accepting the parcel.")
	pending(first)
	f.fx.Exec(t, "UPDATE chat_message SET channel_ingested=true WHERE task_id=$1", first)
	pending("")
	next := f.memberChat(t, viewer, "Team convention: record the inspection date for each return.")
	pending(next)
	f.fx.Exec(t, "DELETE FROM agent_invocation_target WHERE agent_id=$1", f.agent)
	pending("")
}
