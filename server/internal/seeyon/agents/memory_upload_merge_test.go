package agents

import (
	"context"
	"strings"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const reviewPath = "team/entries/receiving.md"

type mergeDB struct {
	extractFixture
	service *Service
}

func mergeFixture(t *testing.T) mergeDB {
	t.Helper()
	f, s := newMemoryUploadDBFixture(t)
	f.fx.Exec(t, `UPDATE agent_runtime SET metadata=jsonb_set(metadata,'{capabilities}',(metadata->'capabilities') || '["seeyon-upload-archive-v1","seeyon-upload-coverage-v1"]'::jsonb) WHERE id=$1`, f.rt)
	return mergeDB{f, s}
}

func rule(quote string) protocol.MemoryExtractionCandidate {
	return protocol.MemoryExtractionCandidate{Reviewed: true, Title: "Receiving", Summary: "Verify before dispatch", Content: quote, SourcePath: reviewPath, Evidence: quote}
}

func (f mergeDB) revision(t *testing.T, body string, candidates ...protocol.MemoryExtractionCandidate) db.SeeyonMemoryUploadInfo {
	t.Helper()
	ctx := context.Background()
	store := f.h.Store
	in := uploadInput{agent: f.agent, request: NewID(), filename: "review.zip", raw: uploadZIP(t, []uploadFixture{{reviewPath, body}})}
	rows, err := store.enqueueUpload(ctx, f.a, in)
	if err != nil || len(rows) != 1 {
		t.Fatalf("enqueue %v rows=%d", err, len(rows))
	}
	j := rows[0]
	cmd, err := store.ClaimUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	report := protocol.MemoryExtractionReport{ClaimToken: cmd.ClaimToken, ArchiveCoverage: testReviewed(t, cmd), Candidates: candidates}
	for i := 0; i < 2; i++ {
		if err = store.ReportUploadExtraction(ctx, f.a.WorkspaceID, f.a.UserID, f.rt, f.daemon, j.ID, report, true); err != nil {
			t.Fatal(err)
		}
	}
	var list struct{ Items []db.SeeyonMemoryUploadInfo }
	fileCall(t, f.service, f.a, "GET", "/memory/uploads?agent_id="+f.agent, nil, 200, &list)
	for _, item := range list.Items {
		if item.ID == j.ID {
			return item
		}
	}
	t.Fatal("missing receipt")
	return j
}

func (f mergeDB) entries(t *testing.T) map[string]Memory {
	t.Helper()
	ms := map[string]Memory{}
	for _, m := range f.memories(t) {
		ms[m.Content] = m
	}
	return ms
}

func TestIncrementalArchiveSkipUpdateInsertAndProtect(t *testing.T) {
	f := mergeFixture(t)
	a := "Preserve the warehouse identifier on each callback."
	b := "The receiving cutoff is strictly above 31 grams after the custodian signs."
	b2 := strings.Replace(b, "31", "35", 1)
	c := "The inventory printer must return its job identifier before a duplicate is dispatched."
	body := "# Spring return\n" + a + "\n" + b + "\n"
	if j := f.revision(t, body, rule(a), rule(b)); j.Status != "completed" {
		t.Fatal(j.ErrorCode)
	}
	before := f.entries(t)
	if len(before) != 2 {
		t.Fatal(before)
	}
	next := strings.Replace(body, b, b2, 1) + c + "\n"
	rewritten := rule(a)
	rewritten.Title = "Different generated title"
	rewritten.Content = "Another summary of the same source."
	j := f.revision(t, next, rewritten, rule(b2), rule(c))
	if j.Status != "completed" {
		t.Fatal(j.ErrorCode)
	}
	after := f.entries(t)
	if len(after) != 3 || before[a].Checksum != after[a].Checksum || before[b].ID != after[b2].ID || before[b].Checksum == after[b2].Checksum || after[c].ID == "" {
		t.Fatalf("wrong result %v", after)
	}
	old := after[b2]
	var edited Memory
	fileCall(t, f.service, f.a, "PATCH", "/memory/"+old.ID, map[string]any{"checksum": old.Checksum, "content": "My private interpretation"}, 200, &edited)
	fileCall(t, f.service, f.a, "DELETE", "/memory/"+after[c].ID, map[string]string{"checksum": after[c].Checksum}, 200, nil)
	b3 := strings.Replace(b2, "35", "37", 1)
	j = f.revision(t, strings.Replace(next, b2, b3, 1), rule(b3), rule(c))
	final := f.entries(t)
	if j.Status != "completed" || len(final) != 2 || final[edited.Content].ID != old.ID || final[edited.Content].Checksum != edited.Checksum || len(j.ResultIds) != 2 {
		t.Fatal(j, final)
	}
}

func TestIncrementalArchiveRequiresProvenReplacement(t *testing.T) {
	a := "The receiving threshold is strictly 27 grams once dispatch is confirmed."
	b := strings.Replace(a, "27", "35", 1)
	t.Run("added lookalike same heading", func(t *testing.T) {
		f := mergeFixture(t)
		x := "# Control\n" + a + "\n"
		f.revision(t, x, rule(a))
		id := f.entries(t)[a].ID
		j := f.revision(t, x+b+"\n", rule(b))
		es := f.entries(t)
		if j.Status != "completed" || len(es) != 2 || es[a].ID != id || es[b].ID == id {
			t.Fatal(j, es)
		}
	})
	t.Run("same vocabulary different campaigns", func(t *testing.T) {
		f := mergeFixture(t)
		f.revision(t, "# Spring campaign\n"+a+"\n", rule(a))
		id := f.entries(t)[a].ID
		j := f.revision(t, "# Autumn campaign\n"+b+"\n", rule(b))
		es := f.entries(t)
		if j.Status != "completed" || len(es) != 2 || es[a].ID != id || es[b].ID == id {
			t.Fatal(j, es)
		}
	})
	t.Run("narrow quote excludes a changed campaign", func(t *testing.T) {
		f := mergeFixture(t)
		old := "积分满20分发券。"
		next := "积分满30分发券。"
		f.revision(t, "新客拉新："+old, rule(old))
		id := f.entries(t)[old].ID
		j := f.revision(t, "老客回流："+next, rule(next))
		es := f.entries(t)
		if j.Status != "completed" || len(es) != 2 || es[old].ID != id || es[next].ID == id {
			t.Fatal(j, es)
		}
	})
	t.Run("reused generic label cannot transfer unrelated subjects", func(t *testing.T) {
		f := mergeFixture(t)
		heading := "# 团队手册\n## 发券规则\n**发放条件**："
		old := "双十一只处理首次充值。"
		next := "中秋按到账笔数发放。"
		f.revision(t, heading+old, rule(old))
		id := f.entries(t)[old].ID
		j := f.revision(t, heading+next, rule(next))
		es := f.entries(t)
		if j.Status == "completed" && es[next].ID == id || es[old].ID != id {
			t.Fatal(j, es)
		}
	})
	t.Run("identical sentence added under a different campaign", func(t *testing.T) {
		f := mergeFixture(t)
		old := "# 夏至\n## 签收\n" + a + "\n"
		f.revision(t, old, rule(a))
		j := f.revision(t, old+"# 冬至\n## 另一活动\n"+a+"\n", rule(a))
		if j.Status != "completed" || len(f.memories(t)) != 2 {
			t.Fatal(j, f.memories(t))
		}
	})
	t.Run("missing new B", func(t *testing.T) {
		f := mergeFixture(t)
		f.revision(t, a, rule(a))
		before := f.entries(t)[a]
		j := f.revision(t, b)
		if j.Status != "failed" || j.ErrorCode != "unresolved_update" || f.entries(t)[a].Checksum != before.Checksum {
			t.Fatal(j)
		}
	})
	t.Run("complete rewrite of one uniquely scoped rule", func(t *testing.T) {
		f := mergeFixture(t)
		heading := "# 春季活动\n## 签收复核顺序\n"
		old := "签收后先由站长复核，再交财务确认。"
		next := "签收后先由财务复核，再交站长确认。"
		f.revision(t, heading+old, rule(old))
		id := f.entries(t)[old].ID
		j := f.revision(t, heading+next, rule(next))
		es := f.entries(t)
		if j.Status != "completed" || len(es) != 1 || es[next].ID != id {
			t.Fatal(j, es)
		}
	})
	t.Run("changed campaign inside a shared heading", func(t *testing.T) {
		f := mergeFixture(t)
		heading := "# 团队手册\n## 退款复核\n"
		old := "春季活动的交接单先人工复核。"
		next := "秋季活动的交接单一律交给门店。"
		f.revision(t, heading+old, rule(old))
		id := f.entries(t)[old].ID
		j := f.revision(t, heading+next, rule(next))
		es := f.entries(t)
		if j.Status != "completed" || len(es) != 2 || es[old].ID != id || es[next].ID == id {
			t.Fatal(j, es)
		}
	})
	t.Run("explicit issue label in same named section", func(t *testing.T) {
		f := mergeFixture(t)
		old := "先检查签名日志，再对照失败返回。"
		next := "先检查回放日志，并补齐交易流水。"
		prefix := "# 春季活动\n## 退款复核\n- **回调缺少字段**："
		f.revision(t, prefix+old, rule(old))
		before := f.entries(t)[old]
		j := f.revision(t, prefix+next, rule(next))
		es := f.entries(t)
		if j.Status != "completed" || len(es) != 1 || es[next].ID != before.ID {
			t.Fatal(j, es)
		}
	})
}

func TestIncrementalArchiveDirectLegacySettingEdit(t *testing.T) {
	f := mergeFixture(t)
	old := "独立的巡检标记必须使用 `CHECK_<date>` 前缀，便于值班期间追踪。"
	next := strings.Replace(old, "CHECK_", "VERIFY_", 1)
	j := f.revision(t, old, rule(old))
	before := f.entries(t)[old]
	// Reproduce a completed !77 job: the archive was cleared after success;
	// neither the lineage table nor source annotations existed yet.
	f.fx.Exec(t, `UPDATE seeyon_agent_memory SET data=data-'upload_anchor' WHERE id=$1`, before.ID)
	f.fx.Exec(t, `DELETE FROM seeyon_memory_upload_lineage WHERE workspace_id=$1`, f.a.WorkspaceID)
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET source_key='' WHERE id=$1`, j.ID)
	j = f.revision(t, next, rule(next))
	es := f.entries(t)
	if j.Status != "completed" || len(es) != 1 || es[next].ID != before.ID {
		t.Fatal(j, es)
	}
}

func TestIncrementalArchiveLegacyNarrowCitationCannotChangeCampaign(t *testing.T) {
	f := mergeFixture(t)
	old := "「门店签收单」的签收重量差超过20克才转人工复核。"
	next := strings.Replace(old, "20", "30", 1)
	j := f.revision(t, "新客拉新："+old, rule(old))
	before := f.entries(t)[old]
	f.fx.Exec(t, `UPDATE seeyon_agent_memory SET data=data-'upload_anchor' WHERE id=$1`, before.ID)
	f.fx.Exec(t, `DELETE FROM seeyon_memory_upload_lineage WHERE workspace_id=$1`, f.a.WorkspaceID)
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET source_key='' WHERE id=$1`, j.ID)
	j = f.revision(t, "老客回流："+next, rule(next))
	if j.Status != "failed" || j.ErrorCode != "unresolved_update" || f.entries(t)[old].Checksum != before.Checksum {
		t.Fatal(j)
	}
}

func TestIncrementalArchiveLegacyDeletionDoesNotSwallowNewFinding(t *testing.T) {
	f := mergeFixture(t)
	old := "Preserve the receiving reference before printing."
	next := "Check the warehouse serial before posting settlement."
	j := f.revision(t, old, rule(old))
	m := f.entries(t)[old]
	fileCall(t, f.service, f.a, "DELETE", "/memory/"+m.ID, map[string]string{"checksum": m.Checksum}, 200, nil)
	f.fx.Exec(t, `UPDATE seeyon_agent_memory SET data=data-'upload_anchor' WHERE id=$1`, m.ID)
	f.fx.Exec(t, `DELETE FROM seeyon_memory_upload_lineage WHERE workspace_id=$1`, f.a.WorkspaceID)
	f.fx.Exec(t, `UPDATE seeyon_memory_upload SET source_key='' WHERE id=$1`, j.ID)
	j = f.revision(t, next, rule(next))
	if j.Status != "failed" || j.ErrorCode != "unresolved_update" || len(f.memories(t)) != 0 {
		t.Fatal(j)
	}
}
