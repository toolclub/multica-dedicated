package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCompactIssueBriefRetainsLegacyAndNodeFields(t *testing.T) {
	op := WorkflowOperation{
		CompactIssueBrief: true,
		ParentIssueID:     uid("11111111-1111-4111-8111-111111111111"),
		InputIssueIDs:     []string{"22222222-2222-4222-8222-222222222222"},
		Node:              Node{ID: "test", Description: "**输入**　V6.3\n\n**注意**　只做桌面回归", Deliverable: "Excel + MR", Acceptance: "覆盖权限"},
		RequestContext:    "Private confirmed history", WorkflowDescription: "Whole workflow introduction",
	}
	got := workflowIssueDescription(op)
	for _, want := range []string{"**输入**\n\nV6.3", "**输出**\n\nExcel + MR", "**验收**\n\n覆盖权限", "**注意**\n\n只做桌面回归", str(op.ParentIssueID), op.InputIssueIDs[0]} {
		if !strings.Contains(got, want) {
			t.Fatalf("brief missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, op.RequestContext) || strings.Contains(got, op.WorkflowDescription) || strings.Count(got, "**输入**") != 1 {
		t.Fatalf("brief leaked repeated context: %s", got)
	}
	op.CompactIssueBrief = false
	if got := workflowIssueDescription(op); !strings.Contains(got, op.RequestContext) || !strings.Contains(got, op.WorkflowDescription) {
		t.Fatalf("existing workflow lost its original description format: %s", got)
	}
}

func TestCompactDeliveryHandoffRetainsParallelInputsAcrossRetry(t *testing.T) {
	f := setupManagedGuard(t)
	ctx := context.Background()
	doc := mustWorkflow(t, f.q, f.ws, f.document)
	graph, err := DecodeGraph(doc.Graph)
	if err != nil {
		t.Fatal(err)
	}

	add := func(id string, state string, inputs string) db.SeeyonWorkflowNode {
		t.Helper()
		issue := f.Issue(t, id, testutil.Cols{"parent_issue_id": str(doc.IssueID), "project_id": f.project, "status": "done"})
		graph.Nodes = append(graph.Nodes, Node{ID: id, Title: id, Description: "Produce " + id, IssueID: issue, Assignee: &Assignee{Type: "member", ID: f.user}})
		node := db.SeeyonWorkflowNode{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: id, Round: 1, DispatchEpoch: 1, IssueID: uid(issue), State: state, InputRounds: []byte(inputs)}
		if err := putNode(ctx, f.q, node); err != nil {
			t.Fatal(err)
		}
		return node
	}
	product := add("product", NodeAccepted, "{}")
	gate := add("Review\n<scope>", NodeAccepted, `{"product":1}`)
	design := add("design", NodeAccepted, "{}")
	other := add("other", NodeAccepted, "{}")
	graph.Edges = []Edge{
		{ID: "p-g", Kind: "dependency", Source: "product", Target: gate.NodeID},
		{ID: "g-w", Kind: "dependency", Source: gate.NodeID, Target: "work"},
		{ID: "d-w", Kind: "dependency", Source: "design", Target: "work"},
	}
	plain, err := json.Marshal(graph)
	if err != nil {
		t.Fatal(err)
	}
	executionGraphBytes, err := json.Marshal(executionGraph{Graph: graph, CompactIssueBrief: true})
	if err != nil {
		t.Fatal(err)
	}
	hash := SemanticPlanHash(doc.ProjectID, graph)
	f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", f.document, plain)
	f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1", f.document, plain)
	work := f.node
	work.InputRounds, err = json.Marshal(map[string]int32{gate.NodeID: 1, design.NodeID: 1})
	if err != nil {
		t.Fatal(err)
	}
	work.State = NodeRunning
	original := "Use the approved V6.3 scope. Preserve the historical approval and all decisions."
	req := mergeWorkflowReworkContext(original, "", graph, []db.SeeyonWorkflowNode{product, gate, design, work}, map[string][]string{"work": {"Include desktop permission evidence"}})
	f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3,request_context=$4 WHERE document_id=$1", f.document, executionGraphBytes, hash, req)
	if err := putNode(ctx, f.q, work); err != nil {
		t.Fatal(err)
	}

	addFile := func(node db.SeeyonWorkflowNode, name string) string {
		t.Helper()
		return f.Insert(t, "attachment", testutil.Cols{
			"workspace_id": f.ws, "issue_id": str(node.IssueID), "uploader_type": "member", "uploader_id": f.user,
			"filename": name, "url": "https://example.test/signed-data", "content_type": "text/markdown", "size_bytes": 1,
		})
	}
	spec := addFile(product, "product <scope> v1.md")
	designNote := addFile(design, "design-v1.md")
	parentSummary := addFile(db.SeeyonWorkflowNode{IssueID: doc.IssueID}, "team-delivery.md")
	otherEvidence := addFile(other, "other-team-work.md")
	mrURL := "https://github.com/acme/design/pull/14"
	pr := f.Insert(t, "github_pull_request", testutil.Cols{
		"workspace_id": f.ws, "installation_id": 551, "repo_owner": "acme", "repo_name": "design", "pr_number": 14,
		"title": "Approved design", "state": "open", "html_url": mrURL, "head_sha": "abc123", "pr_created_at": testutil.Raw("now()"), "pr_updated_at": testutil.Raw("now()"),
	})
	f.InsertNoID(t, "issue_pull_request", testutil.Cols{"issue_id": str(design.IssueID), "pull_request_id": pr}, "issue_id=$1 AND pull_request_id=$2", design.IssueID, pr)

	gitlabMR := "https://gitlab.example.test/acme/spec/-/merge_requests/8"
	vcsPR := f.Insert(t, "vcs_pull_request", testutil.Cols{
		"workspace_id": f.ws, "connection_id": str(f.runtime), "provider": "gitlab", "repo_owner": "acme", "repo_name": "spec", "pr_number": 8,
		"title": "Product spec", "state": "merged", "html_url": gitlabMR, "head_sha": "spec789", "pr_created_at": testutil.Raw("now()"), "pr_updated_at": testutil.Raw("now()"),
	})
	f.InsertNoID(t, "issue_vcs_pull_request", testutil.Cols{"issue_id": str(product.IssueID), "pull_request_id": vcsPR}, "issue_id=$1 AND pull_request_id=$2", product.IssueID, vcsPR)
	currentSelection := &AcceptanceEvidence{Note: "Approved permission baseline", Attachments: []EvidenceAttachment{{ID: spec}}, MergeRequests: []EvidenceMR{{URL: gitlabMR, HeadSHA: "spec789"}}}
	if err := recordStatusAcceptanceEvidence(ctx, f.q, product, hash, currentSelection); err != nil {
		t.Fatal(err)
	}
	longNote := strings.Repeat("核对通讯录范围", 240)
	if err := recordStatusAcceptanceEvidence(ctx, f.q, design, hash, &AcceptanceEvidence{Note: longNote}); err != nil {
		t.Fatal(err)
	}
	if err := recordStatusAcceptanceEvidence(ctx, f.q, other, hash, &AcceptanceEvidence{Note: "Parallel branch only"}); err != nil {
		t.Fatal(err)
	}
	f.Comment(t, str(gate.IssueID), "Review approved the product scope and runtime constraints.")
	f.Comment(t, str(doc.IssueID), "Team decision: retain the current compatibility path.")

	run := func(source string, round int32) (string, string) {
		t.Helper()
		fields := testutil.Cols{"runtime_id": str(f.runtime), "issue_id": str(f.issue), "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user}
		if source != "" {
			fields["retry_of_task_id"] = source
		}
		id := f.Task(t, str(f.agent), fields)
		if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: uid(id), WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: round, DispatchEpoch: 1}); err != nil {
			t.Fatal(err)
		}
		task, err := f.q.GetAgentTask(ctx, uid(id))
		if err != nil {
			t.Fatal(err)
		}
		text, err := TaskContext(ctx, f.q, task)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(text, "signed-data") {
			t.Fatal("handoff exposed a raw attachment URL instead of a permission-checked reference")
		}
		return id, text
	}
	firstID, first := run("", 1)
	for _, want := range []string{deliveryBriefStart, str(doc.IssueID), original, "Include desktop permission evidence", spec, designNote, "Parent Issue artifacts:", parentSummary, "Other completed team work", otherEvidence, str(gate.IssueID), mrURL, "abc123", gitlabMR, "spec789", "Review approved the product scope", "retain the current compatibility path"} {
		if !strings.Contains(first, want) {
			t.Fatalf("initial claim lost %q", want)
		}
	}
	firstHandoff, _, _ := strings.Cut(first, deliveryBriefEnd)
	if !strings.Contains(firstHandoff, "only for missing facts") || strings.Contains(firstHandoff, "Read the parent Issue and") {
		t.Fatal("a compact handoff must not require another parent read")
	}
	if !strings.Contains(firstHandoff, "Approved permission baseline") || strings.Contains(first, "Parallel branch only") {
		t.Fatal("only the acceptance evidence actually consumed by this dispatch belongs in its handoff")
	}
	if strings.Contains(firstHandoff, "<scope>") || !strings.Contains(firstHandoff, `Review\n\u003cscope\u003e`) || !strings.Contains(firstHandoff, `product \u003cscope\u003e v1.md`) {
		t.Fatal("node label or attachment name was not quoted within the handoff")
	}

	newFile := addFile(product, "product-v2.md")
	f.Exec(t, "UPDATE github_pull_request SET head_sha='def456' WHERE id=$1", pr)
	_, retry := run(firstID, 1)
	if strings.Contains(retry, newFile) || strings.Contains(retry, "def456") || !strings.Contains(retry, "abc123") {
		t.Fatal("retry read newer artifacts instead of the prior round's pinned handoff")
	}
	if retryHandoff, _, _ := strings.Cut(retry, deliveryBriefEnd); retryHandoff != firstHandoff {
		t.Fatal("retry changed the first dispatch handoff")
	}
	req = mergeWorkflowReworkContext(original, req, graph, []db.SeeyonWorkflowNode{product, gate, design, work}, map[string][]string{"work": {"Check inactive departments"}})
	f.Exec(t, "UPDATE seeyon_workflow_execution SET request_context=$2 WHERE document_id=$1", f.document, req)
	_, amended := run(firstID, 1)
	brief, _, _ := strings.Cut(amended, deliveryBriefEnd)
	if strings.Count(brief, "Check inactive departments") != 1 || strings.Count(brief, "Include desktop permission evidence") != 1 || !strings.Contains(brief, "abc123") || strings.Contains(brief, "def456") {
		t.Fatal("retry lost its new correction, duplicated existing scope or changed the accepted commit")
	}
	product.Round, gate.Round, work.Round = 2, 2, 2
	gate.InputRounds = []byte(`{"product":2}`)
	work.InputRounds, err = json.Marshal(map[string]int32{gate.NodeID: 2, design.NodeID: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []db.SeeyonWorkflowNode{product, gate, work} {
		if err := putNode(ctx, f.q, n); err != nil {
			t.Fatal(err)
		}
	}
	req = mergeWorkflowReworkContext("Use the approved V6.3 scope with the new supplement.", req, graph, []db.SeeyonWorkflowNode{product, gate, design, work}, map[string][]string{"work": {"Use the second product version"}})
	f.Exec(t, "UPDATE seeyon_workflow_execution SET request_context=$2 WHERE document_id=$1", f.document, req)
	_, next := run("", 2)
	for _, want := range []string{newFile, "def456", "Use the second product version", "new supplement", `Node "product", round 2`, `Node "design", round 1`} {
		if !strings.Contains(next, want) {
			t.Fatalf("rework lost updated or unaffected inputs: %q", want)
		}
	}
	task, err := f.q.GetAgentTask(ctx, uid(firstID))
	if err != nil {
		t.Fatal(err)
	}
	redelivered, err := TaskContext(ctx, f.q, task)
	if err != nil || redelivered != first {
		t.Fatal("a later round changed an already captured handoff")
	}
	// A newer round must not replace the frozen evidence when the v1 claim
	// is redelivered to a v2 daemon, even if the sidecar is read later.
	payload, err := TaskContextV2(ctx, f.q, task)
	if err != nil {
		t.Fatal(err)
	}
	if payload == nil || !strings.Contains(payload.Summary, "Approved permission baseline") {
		t.Fatal("redelivery lost short evidence")
	}
	raw, _ := json.Marshal(AcceptanceEvidence{Note: longNote})
	key := fmt.Sprintf("%x", sha256.Sum256(raw))
	for _, text := range []string{first, payload.Summary, workflowcontext.RenderStreamedTurnContext(*payload)} {
		if strings.Contains(text, longNote) || strings.Contains(text, "Parallel branch only") || !strings.Contains(text, key) || !strings.Contains(text, "workflow execution receipt") {
			t.Fatal("receipt missing, unrelated, or unbounded in dispatch")
		}
	}
	originalEvidence, err := frozenDispatchReceipt(ctx, f.q, uid(f.ws), f.document, uid(firstID), key)
	if err != nil || originalEvidence.Note != longNote {
		t.Fatalf("could not retrieve the exact original receipt after rework: %v", err)
	}
	if _, err := frozenDispatchReceipt(ctx, f.q, uid(f.ws), uid(firstID), uid(firstID), key); err == nil {
		t.Fatal("receipt escaped its document")
	}

	RegisterOrchestration(f.router.(*chi.Mux), f.q, f.Pool, nil)
	path := "/references/" + str(f.document) + "/execution?receipt=" + key
	readback := f.request(t, "GET", path, nil, 200, "X-Actor-Source", "task_token", "X-Task-ID", firstID, "X-Agent-ID", str(f.agent))
	if readback["note"] != longNote {
		t.Fatal("receipt API did not return the frozen selection")
	}

	_, stale := run(firstID, 2)
	if !strings.Contains(stale, newFile) || !strings.Contains(stale, "def456") {
		t.Fatal("different round improperly inherited an old retry handoff")
	}
}

func TestCompactHandoffBeforeStartReceipt(t *testing.T) {
	nodes := []ExecutionNode{
		{NodeID: "work", Round: 2, DispatchEpoch: 3},
		{NodeID: "design", Round: 1, State: NodeAccepted},
		{NodeID: "unrelated", Round: 1, State: NodeAccepted},
	}
	edges := []Edge{{Kind: "dependency", Source: "design", Target: "work"}, {Kind: "feedback", Source: "unrelated", Target: "work"}}
	binding := db.SeeyonWorkflowRun{NodeID: "work", Round: 2, DispatchEpoch: 3}
	got, err := upstreamDeliverySources(t.Context(), nil, nodes, binding, edges)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].NodeID != "design" {
		t.Fatalf("a claim before the start receipt lost its direct input: %+v", got)
	}
	nodes[0].InputRounds = map[string]int32{"design": 2}
	if got, err := upstreamDeliverySources(t.Context(), nil, nodes, binding, edges); err != nil || len(got) != 0 {
		t.Fatalf("different upstream round was treated as the recorded input: %+v", got)
	}
}

func TestReceiptPreviewSharesBudgetAcrossUpstreamNodes(t *testing.T) {
	source := func(id string, round int32, note string) string {
		raw, err := json.Marshal(AcceptanceEvidence{Note: note})
		if err != nil {
			t.Fatal(err)
		}
		return deliverySourceLine(ExecutionNode{NodeID: id, State: NodeAccepted, Round: round}, nil) + receiptMarker + string(raw)
	}
	first := strings.Repeat("验", 100)
	second := strings.Repeat("审", 100)
	// The marker inside a user-supplied label or note is data.
	quoted := "design" + receiptMarker + `{"label":1}`
	handoff := deliveryBriefStart + source(quoted, 1, first) + "\n" + source("development", 2, second+receiptMarker) + deliveryBriefEnd
	frozen := workflowcontext.Payload{Managed: true, Summary: handoff, StateJSON: `{"revision":42}`}
	payload := frozen
	compactReceiptPreview(&payload)
	if !utf8.ValidString(payload.Summary) || !strings.Contains(payload.Summary, first) || strings.Contains(payload.Summary, second) || !strings.Contains(payload.Summary, `"development", round 2`) {
		t.Fatal("inline receipts should share one byte budget and retain node and round references")
	}
	if strings.Contains(payload.StateJSON, second) || !strings.Contains(payload.StateJSON, `"revision":42`) {
		t.Fatal("sidecar passed inline or lost other dispatch data")
	}
	legacy := renderLegacyFromV2Payload("", frozen)
	if !strings.Contains(legacy, first) || strings.Contains(legacy, second) || !strings.Contains(legacy, "workflow execution receipt") {
		t.Fatal("legacy provider lost the short receipt or inlined the long one")
	}
}

func TestCoordinatorWithoutNodeRunKeepsReceiptsOutOfProviderInput(t *testing.T) {
	var nodes []ExecutionNode
	for i := 0; i < 16; i++ {
		nodes = append(nodes, ExecutionNode{NodeID: fmt.Sprint("branch-", i), Round: 2, State: NodeAccepted, AcceptanceEvidence: &AcceptanceEvidence{Note: strings.Repeat("验", 1900) + fmt.Sprint(i)}})
	}
	raw, err := json.Marshal(v2StateEnvelope{Execution: &ExecutionStatus{Nodes: nodes}})
	if err != nil {
		t.Fatal(err)
	}
	frozen := workflowcontext.Payload{WorkflowID: "plan", Managed: true, Role: "coordinator", StateJSON: string(raw)}
	projected := frozen
	compactReceiptPreview(&projected)
	for name, body := range map[string]string{"file": workflowcontext.RenderTurnContext(projected, projected.Paths(".")), "stream": workflowcontext.RenderStreamedTurnContext(projected), "legacy": renderLegacyFromV2Payload("", frozen)} {
		if strings.Contains(body, strings.Repeat("验", 100)) || !strings.Contains(body, "workflow execution receipt") {
			t.Fatalf("%s inlined unrelated branches or omitted exact lookup", name)
		}
	}
	var env v2StateEnvelope
	if err := json.Unmarshal([]byte(projected.StateJSON), &env); err != nil {
		t.Fatal(err)
	}
	r := dispatchReceipts{want: env.Execution.Nodes[15].AcceptanceReceipt}
	r.project(&frozen)
	if r.found == nil || r.found.Note != nodes[15].AcceptanceEvidence.Note {
		t.Fatal("could not recover original receipt")
	}
}

func TestRetainedHandoffPreservesConsumedReceipts(t *testing.T) {
	for _, compact := range []bool{false, true} {
		t.Run(fmt.Sprintf("compact=%t", compact), func(t *testing.T) {
			ctx := t.Context()
			f := setupManagedGuard(t)
			d := mustWorkflow(t, f.q, f.ws, f.document)
			graph, err := DecodeGraph(d.Graph)
			if err != nil {
				t.Fatal(err)
			}
			add := func(id string, round int32, inputs string) db.SeeyonWorkflowNode {
				t.Helper()
				issue := f.Issue(t, id, testutil.Cols{"parent_issue_id": str(d.IssueID), "status": "done"})
				graph.Nodes = append(graph.Nodes, Node{ID: id, Title: id, Description: "Review " + id, IssueID: issue, Assignee: &Assignee{Type: "member", ID: f.user}})
				n := db.SeeyonWorkflowNode{WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: id, Round: round, IssueID: uid(issue), State: NodeAccepted, InputRounds: []byte(inputs), DispatchEpoch: int64(round)}
				if round > 1 {
					n.RetainedFromRound = 1
				}
				if err := putNode(ctx, f.q, n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			// Two parallel reviewers used different revisions of the same design.
			// Neither used the latest revision or the unrelated branch.
			design := add("design", 3, "{}")
			add("frontend", 1, `{"design":1}`)
			add("backend", 1, `{"design":2,"legacy":1}`)
			legacy := add("legacy", 2, "{}")
			spec := add("spec", 1, "{}")
			other := add("other", 1, "{}")
			graph.Edges = []Edge{
				{ID: "sd", Kind: "dependency", Source: "spec", Target: "design"},
				{ID: "df", Kind: "dependency", Source: "design", Target: "frontend"},
				{ID: "db", Kind: "dependency", Source: "design", Target: "backend"},
				{ID: "lb", Kind: "dependency", Source: "legacy", Target: "backend"},
				{ID: "fw", Kind: "dependency", Source: "frontend", Target: "work"},
				{ID: "bw", Kind: "dependency", Source: "backend", Target: "work"},
			}
			plain, _ := json.Marshal(graph)
			raw, _ := json.Marshal(executionGraph{Graph: graph, CompactIssueBrief: compact})
			hash := SemanticPlanHash(d.ProjectID, graph)
			f.Exec(t, "UPDATE seeyon_workflow_document SET graph=$2 WHERE id=$1", f.document, plain)
			f.Exec(t, "UPDATE seeyon_workflow_revision SET graph=$2 WHERE document_id=$1", f.document, plain)
			f.Exec(t, "UPDATE seeyon_workflow_execution SET graph=$2,plan_hash=$3 WHERE document_id=$1", f.document, raw, hash)
			f.Exec(t, `UPDATE seeyon_workflow_node SET state='running',input_rounds='{"frontend":1,"backend":1}' WHERE document_id=$1 AND node_id='work'`, f.document)
			for _, input := range []struct {
				node db.SeeyonWorkflowNode
				note string
			}{{spec, "permission baseline"}, {design, "latest-only"}, {other, "unrelated-only"}} {
				if err := recordStatusAcceptanceEvidence(ctx, f.q, input.node, hash, &AcceptanceEvidence{Note: input.note}); err != nil {
					t.Fatal(err)
				}
			}
			for _, input := range []db.SeeyonWorkflowNode{legacy, design} {
				f.Insert(t, "attachment", testutil.Cols{
					"workspace_id": f.ws, "issue_id": str(input.IssueID), "uploader_type": "member", "uploader_id": f.user,
					"filename": "latest-only.md", "url": "https://example.test/new/" + input.NodeID, "content_type": "text/markdown", "size_bytes": 1,
				})
			}
			long := &AcceptanceEvidence{Note: strings.Repeat("已核对停用部门。", 150), MergeRequests: []EvidenceMR{{URL: "https://example.test/mr/1", HeadSHA: "approved-sha-1"}}}
			op := func(kind string, round int32, evidence *AcceptanceEvidence) {
				t.Helper()
				data, _ := json.Marshal(WorkflowOperation{IssueID: design.IssueID, InputRounds: map[string]int32{"spec": 1}, AcceptanceEvidence: evidence})
				f.Exec(t, `INSERT INTO seeyon_workflow_operation(workspace_id,document_id,operation_key,node_id,round,kind,state,payload,dispatch_epoch) VALUES($1,$2,$3,'design',$4::int,$5,'completed',$6,$4::int)`, uid(f.ws), f.document, fmt.Sprintf("%s-%d", kind, round), round, kind, data)
			}
			op("start", 1, nil)
			op("accept", 1, long)
			op("accept_evidence", 2, &AcceptanceEvidence{Note: "second baseline"})
			b, _ := json.Marshal(long)
			key := fmt.Sprintf("%x", sha256.Sum256(b))
			for _, v2 := range []bool{false, true} {
				id := uid(f.Task(t, str(f.agent), testutil.Cols{"runtime_id": str(f.runtime), "issue_id": str(f.issue), "status": "running", "originator_user_id": f.user, "accountable_user_id": f.user}))
				if err := f.q.SeeyonBindWorkflowRun(ctx, db.SeeyonBindWorkflowRunParams{TaskID: id, WorkspaceID: uid(f.ws), DocumentID: f.document, NodeID: "work", Round: 1, DispatchEpoch: 1}); err != nil {
					t.Fatal(err)
				}
				task, err := f.q.GetAgentTask(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				var text string
				if v2 {
					p, err := TaskContextV2(ctx, f.q, task)
					if err != nil || p == nil {
						t.Fatalf("v2: %v", err)
					}
					text = p.Summary + p.StateJSON
				} else {
					text, err = TaskContext(ctx, f.q, task)
					if err != nil {
						t.Fatal(err)
					}
				}
				for _, want := range []string{`Node "design", round 1`, `Node "design", round 2`, `Node "legacy", round 1 (retained input, original receipt unavailable)`, "permission baseline", "approved-sha-1", "second baseline", key} {
					if strings.Count(text, want) != 1 {
						t.Errorf("v2=%t: expected one occurrence of %q", v2, want)
					}
				}
				for _, omit := range []string{"latest-only", "unrelated-only", long.Note} {
					if strings.Contains(text, omit) {
						t.Errorf("v2=%t: unrelated or unbounded receipt in handoff", v2)
					}
				}
				receipt, err := frozenDispatchReceipt(ctx, f.q, uid(f.ws), f.document, id, key)
				if err != nil || receipt.Note != long.Note {
					t.Errorf("v2=%t: retained input receipt not found: %v", v2, err)
				}
			}
		})
	}
}
