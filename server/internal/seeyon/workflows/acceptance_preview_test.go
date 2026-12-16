package workflows

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestLongReceiptDeliversSelectedRevisionAcrossTransports(t *testing.T) {
	const wf = "32ef6deb-5ac6-4e8d-89f5-b92c32395a68"
	const sha = "b7312e01fedcba9876543210abcdef0123456789"
	const restriction = "约束：只在测试环境部署"
	const url = "https://gitlab.example/org/addrs/-/merge_requests/157"
	note := strings.Repeat("背景", 200) + "\n" + restriction + "\n" + strings.Repeat("证据", 200)
	e := &AcceptanceEvidence{Note: note, MergeRequests: []EvidenceMR{{URL: url, HeadSHA: sha}}, Attachments: []EvidenceAttachment{{ID: "id-A"}}}
	node := ExecutionNode{NodeID: "review", State: NodeAccepted, Round: 3, AcceptanceEvidence: e}
	raw, _ := json.Marshal(e)
	envelope, _ := json.Marshal(v2StateEnvelope{Execution: &ExecutionStatus{Nodes: []ExecutionNode{node}}})
	// Older plans keep input receipts in the frozen execution instead of the handoff.
	for _, viaStatus := range []bool{true, false} {
		p := workflowcontext.Payload{Managed: true, Role: "worker", WorkflowID: wf, StateJSON: `{"revision":3}`}
		if viaStatus {
			p.StateJSON = string(envelope)
		} else {
			p.Summary = deliveryBriefStart + deliverySourceLine(node, nil) + receiptMarker + string(raw) + deliveryBriefEnd
		}
		frozen := p
		compactReceiptPreview(&p)
		snap := db.SeeyonWorkflowTaskSnapshot{DocumentID: uid(wf), Text: "plan"}
		legacyInput := "<workflow_managed_snapshot>\n" + frozen.Summary + "plan\n<workflow_platform_rules role=\"worker\">rules</workflow_platform_rules>\n"
		if viaStatus {
			status, _ := json.Marshal(ExecutionStatus{Nodes: []ExecutionNode{node}})
			legacyInput += "<workflow_coordination_observation>\n" + string(status) + "\n</workflow_coordination_observation>"
		}
		legacyInput += "\n</workflow_managed_snapshot>"
		r := dispatchReceipts{remaining: coordinatorPreviewBytes}
		for name, body := range map[string]string{"file": workflowcontext.RenderTurnContext(p, p.Paths(".")), "stream": workflowcontext.RenderStreamedTurnContext(p), "downgrade": renderLegacyFromV2Payload("", frozen), "native legacy": r.legacy(legacyInput, snap)} {
			for _, fact := range []string{sha, url, restriction, "id-A", `"review", round 3`, "authenticated GET"} {
				if !strings.Contains(body, fact) {
					t.Fatalf("viaStatus=%v %s lost %q: %s", viaStatus, name, fact, body)
				}
			}
			if strings.Count(body, sha) != 1 || strings.Contains(body, note) || !utf8.ValidString(body) {
				t.Fatalf("%s duplicated or lost evidence budget", name)
			}
		}
	}
}

func TestReceiptFactsRemainBoundedAndAssociatedAcrossParallelNodes(t *testing.T) {
	var lines []string
	for i := 0; i < 24; i++ {
		n := ExecutionNode{NodeID: fmt.Sprintf("node-%d", i), Round: int32(i + 1), State: NodeAccepted}
		if i == 0 {
			n.NodeID += receiptMarker + "{"
		}
		raw, _ := json.Marshal(AcceptanceEvidence{Note: strings.Repeat("长验收说明", 150), MergeRequests: []EvidenceMR{{URL: fmt.Sprintf("https://example.test/repo/-/merge_requests/%d", i), HeadSHA: fmt.Sprintf("%040x", i+1)}}})
		lines = append(lines, deliverySourceLine(n, nil)+receiptMarker+string(raw))
	}
	r := dispatchReceipts{remaining: coordinatorPreviewBytes}
	result := r.handoff(strings.Join(lines, "\n"))
	if r.remaining < 0 || strings.Contains(result, strings.Repeat("长验收说明", 150)) || strings.Count(result, "; acceptance_receipt=") != len(lines) {
		t.Fatal("parallel input lost the receipt key, exceeded its budget, or inlined a long note")
	}
	for i, line := range strings.Split(result, "\n") {
		if strings.Contains(line, "selected MR") && !strings.Contains(line, fmt.Sprintf("%040x", i+1)) {
			t.Fatal("associated a selected head with the wrong branch")
		}
	}
}

func TestNotesDoNotManufactureApprovedHeadsAndExistingKeysStillResolve(t *testing.T) {
	const sha = "b7312e01fedcba9876543210abcdef0123456789"
	note := strings.Repeat("background. ", 80) + "\nConstraints: do not deploy.\nRejected commit " + sha + "\n" + strings.Repeat("tail ", 80)
	out, complete := selectedEvidencePreview(&AcceptanceEvidence{Note: note}, 300)
	if complete || !strings.Contains(out, sha) || strings.Contains(out, "selected MR") || !strings.Contains(out, "do not deploy.") || len(out) > 300 {
		t.Fatalf("unfaithful note preview: %q", out)
	}
	e := &AcceptanceEvidence{Note: "compact"}
	raw, _ := json.Marshal(e)
	id := (&dispatchReceipts{}).key(e)
	r := dispatchReceipts{remaining: coordinatorPreviewBytes, want: id}
	r.handoff(deliverySourceLine(ExecutionNode{NodeID: "n", Round: 1}, nil) + receiptMarker + string(raw))
	if r.found == nil || r.found.Note != e.Note {
		t.Fatal("receipt lookup must not depend on whether the projection still overflows")
	}
}

func TestLatePinnedCommitPrecedesLongParallelNotes(t *testing.T) {
	const sha = "3210b7312e01fedcba9876543210abcdef012345"
	var lines []string
	var nodes []ExecutionNode
	for i := 0; i < 12; i++ {
		e := &AcceptanceEvidence{Note: strings.Repeat("仅在测试环境验收", 120)}
		if i == 11 {
			e.MergeRequests = []EvidenceMR{{URL: "https://example.test/team/project/-/merge_requests/17", HeadSHA: sha}}
		}
		n := ExecutionNode{NodeID: fmt.Sprintf("branch-%d", i), Round: 3, State: NodeAccepted, AcceptanceEvidence: e}
		nodes = append(nodes, n)
		raw, _ := json.Marshal(e)
		lines = append(lines, deliverySourceLine(n, nil)+receiptMarker+string(raw))
	}
	r := dispatchReceipts{remaining: coordinatorPreviewBytes}
	brief := r.handoff(strings.Join(lines, "\n"))
	if !strings.Contains(strings.Split(brief, "\n")[11], sha) || r.remaining < 0 {
		t.Fatal("earlier notes displaced a pinned revision")
	}
	r = dispatchReceipts{remaining: coordinatorPreviewBytes}
	preview := r.execution(&ExecutionStatus{Nodes: nodes}, true)
	if !strings.Contains(preview, sha) || !strings.Contains(preview, "branch-11") || r.remaining < 0 {
		t.Fatal("execution preview lost the pinned revision")
	}
}
