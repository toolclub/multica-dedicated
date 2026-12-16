package agents

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
)

func TestTaskRecallFindsComplementaryExperienceWithoutMemoryReminder(t *testing.T) {
	makeEntry := func(title, content string) agentmemory.Entry {
		return agentmemory.Entry{ID: NewID(), Kind: "experience", LoadMode: "on_demand", Title: title, Content: content}
	}
	entries := []agentmemory.Entry{
		makeEntry("盘点单提交后留在编辑框", "连续录入打开时提交后编辑框会保留。"),
		makeEntry("盘点单默认分页", "提交后可按编号查询，第一页未必有新记录。"),
		makeEntry("签收单退回流程", "提交以后等待复核。"),
	}
	recallTaskExperiences(entries, "盘点单提交了还停在编辑框，第一页也找不到，怎么回事？", nil)
	if !entries[0].Selected || !entries[1].Selected || entries[2].Selected {
		t.Fatalf("incorrect recall for a natural-language question: %v / %v / %v", entries[0].Selected, entries[1].Selected, entries[2].Selected)
	}
	for i := range entries {
		entries[i].Selected = false
	}
	recallTaskExperiences(entries, "帮我修一下", nil)
	for _, e := range entries {
		if e.Selected {
			t.Fatal("a generic request selected a particular procedure")
		}
	}
}

func TestTaskRecallNeverPromotesRulesAndPreservesSummaryBudget(t *testing.T) {
	rule := agentmemory.Entry{ID: NewID(), Kind: "rule", LoadMode: "on_demand", Title: "Inventory count"}
	entries := []agentmemory.Entry{rule}
	for range 12 {
		entries = append(entries, agentmemory.Entry{ID: NewID(), Kind: "experience", Title: "Inventory count", Content: strings.Repeat("a", 1450), LoadMode: "on_demand"})
	}
	recallTaskExperiences(entries, "inventory count mismatch", nil)
	n, size := 0, 0
	for _, e := range entries {
		if e.Selected {
			n++
			size += len(e.Title) + len(e.Content) + 128
		}
	}
	if entries[0].Selected || n < 1 || n > 4 || size > agentmemory.DefaultInlineExperienceBytes {
		t.Fatalf("over budget, or treated a rule as an optional source: count=%d, size=%d", n, size)
	}
}

func TestTaskRecallKeepsSiblingEnvironmentsSeparate(t *testing.T) {
	makeEntry := func(id, title string) agentmemory.Entry {
		return agentmemory.Entry{ID: id, Kind: "experience", LoadMode: "on_demand", Title: title}
	}
	entries := []agentmemory.Entry{
		makeEntry("01", "lab52 测试区发运批次按托盘计数"),
		makeEntry("02", "lab51 测试区发运批次按箱计数"),
	}
	recallTaskExperiences(entries, "lab51 测试区的发运批次怎么计数？", nil)
	if entries[0].Selected || !entries[1].Selected {
		t.Fatal("borrowed a sibling environment's definition")
	}
	for i := range entries {
		entries[i].Selected = false
	}
	recallTaskExperiences(entries, "测试区的发运批次怎么计数？", nil)
	if !entries[0].Selected || !entries[1].Selected {
		t.Fatal("ambiguous question silently discarded a plausible source")
	}
}

func TestSearchableExperienceOnlyTravelsWithMatchingAuthorizedTask(t *testing.T) {
	project := NewID()
	agent := NewID()
	var rows []Memory
	for range 100 {
		rows = append(rows, Memory{ID: NewID(), AgentID: agent, Scope: "agent", Kind: "experience", Title: "Ordinary unrelated experience", LoadMode: "on_demand", Status: "active"})
	}
	match := Memory{ID: NewID(), AgentID: agent, Scope: "agent", Kind: "experience", Title: "Coolant valve calibration", Content: "Our measured operating point.", ProjectID: project, LoadMode: "on_demand", Status: "searchable", SourceType: "upload", TaskType: "chat"}
	rows = append(rows, match)
	for _, change := range []func(*Memory){
		func(m *Memory) { m.Status = "disabled" },
		func(m *Memory) { m.Status = "pending" },
		func(m *Memory) { m.Scope = "listing" },
		func(m *Memory) { m.ProjectID = NewID() },
		func(m *Memory) { m.TaskType = "issue" },
		func(m *Memory) { m.AgentID = NewID() },
	} {
		excluded := match
		excluded.ID = NewID()
		change(&excluded)
		rows = append(rows, excluded)
	}
	for _, run := range []struct {
		private bool
		prompt  string
		want    bool
	}{
		{true, "The coolant valve needs calibration", true},
		{true, "Hello there", false},
		{false, "The coolant valve needs calibration", false},
	} {
		b := agentmemory.Bundle{AgentID: agent}
		pin := projectTaskExperiences(&b, rows, nil, run.private, project, "chat", run.prompt)
		found := false
		for _, e := range b.Entries {
			if e.Title == match.Title {
				if e.ID != match.ID || !e.Selected {
					t.Fatal("searchable source crossed an authorization or status filter")
				}
				found = true
			}
		}
		wantCount := 0
		if run.private {
			wantCount = 100
		}
		if run.want {
			wantCount++
		}
		if found != run.want || (pin == project) != run.want || len(b.Entries) != wantCount {
			t.Fatalf("unrelated or unavailable searchable experience reached the snapshot: found=%v, pin=%q, entries=%d", found, pin, len(b.Entries))
		}
	}
}

func TestSearchableExperienceCannotCrowdOutExistingTaskRules(t *testing.T) {
	b := agentmemory.Bundle{}
	for range agentmemory.MaxEntries {
		b.Entries = append(b.Entries, agentmemory.Entry{ID: NewID(), Kind: "rule", Selected: true})
	}
	extra := agentmemory.Entry{ID: NewID(), Kind: "experience", LoadMode: "on_demand", Selected: true}
	b.Entries = append(b.Entries, extra)
	searchable := map[string]string{extra.ID: NewID()}
	if pin := trimSearchableEntries(&b, searchable, nil, ""); pin != "" || len(b.Entries) != agentmemory.MaxEntries || b.Entries[len(b.Entries)-1].Kind != "rule" {
		t.Fatal("overflow changed the v2 entry limit, retained a stale project scope or dropped a rule")
	}
	stable := agentmemory.Entry{ID: NewID(), Kind: "experience", Selected: true}
	b.Entries = []agentmemory.Entry{extra, stable}
	trimSearchableEntries(&b, searchable, nil, "")
	if len(b.Entries) != 2 || b.Entries[0].ID != extra.ID {
		t.Fatal("a weaker active candidate displaced the best searchable source in the prompt")
	}
	b.Entries = []agentmemory.Entry{{Content: strings.Repeat("x", agentmemory.MaxBundleBytes-1024)}, extra}
	b.Entries[1].Content = strings.Repeat("y", 2048)
	if pin := trimSearchableEntries(&b, searchable, nil, ""); pin != "" || len(b.Entries) != 1 {
		t.Fatal("overflow exceeds the v2 byte limit")
	}
}

func TestTaskRecallCountsIdenticalUploadEvidenceOnce(t *testing.T) {
	var rows []Memory
	for i := range 6 {
		m := Memory{ID: NewID(), Kind: "experience", LoadMode: "on_demand", Scope: "agent", SourceType: "upload", Status: "active", Title: "June coolant inspection", Summary: "Inspect the service valve", Content: "Ensure the seal is intact.", SourceEvidence: "A verified observation from the archive"}
		if i == 3 {
			m.SourceEvidence = "A second verified quotation for the same observation"
		}
		if i == 5 {
			m.Summary = "Winter inspection"
			m.Content = "Use a cold-resistant seal."
		}
		rows = append(rows, m)
	}
	b := agentmemory.Bundle{}
	projectTaskExperiences(&b, rows, nil, true, "", "chat", "How should I inspect the service valve during the June coolant inspection?")
	selected := map[string]int{}
	for _, e := range b.Entries {
		if e.Selected {
			selected[e.Summary]++
		}
	}
	if len(b.Entries) != 6 || len(selected) != 2 || selected[agentmemory.UploadedExperiencePrefix+"Inspect the service valve"] != 1 {
		t.Fatalf("duplicate backups consumed suggestions or a distinct variant was dropped: %v", selected)
	}
}

func TestTaskRecallPrefersCurrentCommentOverLongInheritedIssue(t *testing.T) {
	rows := []Memory{
		{ID: NewID(), Kind: "experience", Scope: "agent", LoadMode: "on_demand", Status: "active", Title: "lab51 冷链批次盘点"},
		{ID: NewID(), Kind: "experience", Scope: "agent", LoadMode: "on_demand", Status: "active", Title: "lab52 冷链批次盘点"},
		{ID: NewID(), Kind: "rule", Scope: "listing", LoadMode: "matched", Status: "active", Tags: []string{"prior-requirement"}},
	}
	background := "lab52 冷链批次盘点 prior-requirement\n" + strings.Repeat("unrelated background ", 3000)
	for _, tc := range []struct{ query, want string }{
		{"这次要查 lab51 冷链批次盘点", rows[0].ID},
		{"帮我修一下", rows[1].ID},
	} {
		b := agentmemory.Bundle{}
		projectTaskExperiences(&b, rows, nil, true, "", "issue", tc.query, background)
		for _, e := range b.Entries {
			if e.Selected != (e.Kind == "rule" || e.ID == tc.want) {
				t.Fatalf("selected %s=%t for %q", e.Title, e.Selected, tc.query)
			}
		}
	}
}

func TestTaskRecallLeavesRoomForSecondPartOfQuestion(t *testing.T) {
	var entries []agentmemory.Entry
	for _, topic := range []string{"支架", "隔板", "推车", "外箱", "滑轨", "铭牌"} {
		entries = append(entries, agentmemory.Entry{ID: NewID(), Kind: "experience", LoadMode: "on_demand", Title: topic, Summary: "北侧冷藏中心装卸货柜现场核查记录", Content: "记录选用尺寸与承载上限。"})
	}
	entry := agentmemory.Entry{ID: NewID(), Kind: "experience", LoadMode: "on_demand", Title: "值班员入场", Summary: "夜班交接", Content: "夜班值班员应从西门入口登记。"}
	entries = append(entries, entry)
	recallTaskExperiences(entries, "北侧冷藏中心装卸货柜现场核查时，夜班值班员从哪个入口进？", nil)
	var source, staff bool
	for _, e := range entries {
		if e.Selected {
			if e.ID == entry.ID {
				staff = true
			} else {
				source = true
			}
		}
	}
	if !staff || !source {
		t.Fatal("sources with one shared heading obscured a distinct part of the question")
	}
}

func TestCountRequestPrefersMeasuredSourcesAndKeepsStrongPointersPrivate(t *testing.T) {
	agent := NewID()
	var rows []Memory
	for _, title := range []string{"North rack: 18 units", "East rack: 13 units", "West rack: 15 units", "South rack: 17 units", "Main rack: 16 units", "Overflow rack: 12 units", "Spare rack: 11 units"} {
		rows = append(rows, Memory{ID: NewID(), AgentID: agent, Scope: "agent", Kind: "experience", SourceType: "upload", Status: "searchable", LoadMode: "on_demand", Title: title, Summary: "Cold room inspection", Content: "Verified inventory: " + title})
	}
	rows = append(rows, Memory{ID: NewID(), AgentID: agent, Scope: "agent", Kind: "experience", SourceType: "upload", Status: "searchable", LoadMode: "on_demand", Title: "Cold room inspection inventory index", Summary: "Find the documents for each rack.", Content: "Documents moved to another folder in 2026-02."})
	for _, private := range []bool{true, false} {
		b := agentmemory.Bundle{AgentID: agent}
		projectTaskExperiences(&b, rows, nil, private, "", "issue", "How many units were found in the cold room rack inspection?")
		var inline, hints int
		for _, e := range b.Entries {
			if e.Selected {
				inline++
			}
			if agentmemory.RelatedUpload(e) {
				hints++
			}
			if strings.Contains(e.Title, "inventory index") {
				t.Fatal("a directory date was treated as an inventory measurement")
			}
		}
		if private && (inline != 4 || hints != 2 || len(b.Entries) != 6) || !private && len(b.Entries) != 0 {
			t.Fatalf("incorrect private delivery: inline=%d pointers=%d total=%d", inline, hints, len(b.Entries))
		}
	}
	if e := taskMemoryEntry(Memory{Kind: "experience", SourceType: "manual", Scope: "agent", LoadMode: "on_demand", Summary: agentmemory.RelatedUploadPrefix + "invented"}); agentmemory.RelatedUpload(e) {
		t.Fatal("manual summary impersonated a task-scoped source hint")
	}
}

func TestIndexedTaskPreparesEveryEligibleExperienceAsFiles(t *testing.T) {
	const topic = "订单归档标题"
	const body = "归档正文只从条目文件读取。"
	const summary = "索引也不应复制摘要。"
	const project = "workspace-project"
	agent, workspace, task := NewID(), NewID(), NewID()
	b := agentmemory.Bundle{Format: agentmemory.Format, AgentID: agent, WorkspaceID: workspace, TaskID: task, IndexedExperiences: true}
	experience := Memory{Kind: "experience", AgentID: agent, Scope: "agent", SourceType: "upload", LoadMode: "on_demand", ProjectID: project}
	rows := make([]Memory, 0, 509)
	for i := 0; i < 506; i++ {
		m := experience
		m.ID, m.Title, m.Summary, m.Content, m.Status = NewID(), fmt.Sprintf("%s %03d", topic, i), summary, body, "searchable"
		if i < 99 {
			m.Status = "active"
		}
		if i == 0 {
			m.LoadMode = "matched"
		}
		rows = append(rows, m)
	}
	other := rows[1]
	other.ID, other.ProjectID = NewID(), "different-project"
	disabled := rows[2]
	disabled.ID, disabled.Status = NewID(), "disabled"
	rule := rows[3]
	rule.ID, rule.Kind, rule.LoadMode = NewID(), "rule", "always"
	rule.Title, rule.Summary, rule.Content = "执行规则", "", "运行必须执行的检查。"
	rows = append(rows, other, disabled, rule)
	if pin := projectTaskExperiences(&b, rows, nil, true, project, "chat", rows[0].Title); pin != project || len(b.Entries) != 507 {
		t.Fatalf("full authorized library was not projected: project=%q count=%d", pin, len(b.Entries))
	}
	for _, e := range b.Entries {
		if e.Selected && e.Kind == "experience" || e.ID == other.ID || e.ID == disabled.ID {
			t.Fatal("unexpected experience selection or escaped scope")
		}
	}
	b.Seal()
	dir := t.TempDir()
	delivery, err := agentmemory.Materialize(context.Background(), dir, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(delivery.Release)
	index, err := os.ReadFile(delivery.IndexPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range rows[:506] {
		if !strings.Contains(string(index), m.Title) {
			t.Fatalf("missing index entry: %s", m.Title)
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(delivery.IndexPath), "experiences", m.ID+".md"))
		if err != nil || string(data) != body {
			t.Fatalf("wrong memory file for %s: %v", m.Title, err)
		}
	}
	if strings.Contains(string(index), summary) || strings.Contains(string(index), body) ||
		strings.Contains(delivery.Instructions, topic) || strings.Contains(delivery.Instructions, body) ||
		!strings.Contains(delivery.Instructions, rule.Content) {
		t.Fatal("experience text leaked into index or prompt, or required rule was lost")
	}
	replayed, err := agentmemory.Materialize(context.Background(), dir, b)
	if err != nil || replayed.IndexPath != delivery.IndexPath {
		t.Fatalf("large manifest could not be reused: %v", err)
	}
	t.Cleanup(replayed.Release)

	guest := agentmemory.Bundle{IndexedExperiences: true, AgentID: agent}
	projectTaskExperiences(&guest, rows, nil, false, project, "chat", rows[0].Title)
	if len(guest.Entries) != 0 {
		t.Fatal("indexed private experiences exposed to a non-owner")
	}
}

func TestLargeActiveNotebookFitsLegacyTaskAndFullIndex(t *testing.T) {
	agent := NewID()
	rows := make([]Memory, 549)
	for i := range rows {
		rows[i] = Memory{ID: NewID(), AgentID: agent, Scope: "agent", Status: "active", Kind: "experience", LoadMode: "on_demand", Title: "Ordinary item", Content: "Ordinary item"}
	}
	rows[548].Title = "Cold storage calibration"
	rows[548].Content = "Cold storage calibration under freezing conditions."
	for _, indexed := range []bool{false, true} {
		b := agentmemory.Bundle{AgentID: agent, IndexedExperiences: indexed}
		projectTaskExperiences(&b, rows, nil, true, "", "issue", "Cold storage calibration")
		want := agentmemory.MaxEntries
		if indexed {
			want = len(rows)
		}
		if len(b.Entries) != want {
			t.Fatalf("indexed=%v got %d", indexed, len(b.Entries))
		}
		found := false
		for _, e := range b.Entries {
			if e.ID == rows[548].ID {
				found = true
				if e.Selected == indexed {
					t.Fatal("unexpected inline selection", indexed)
				}
			}
		}
		if !found {
			t.Fatal("relevant last entry was dropped", indexed)
		}
	}
}
