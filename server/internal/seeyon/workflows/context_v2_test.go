package workflows

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestWorkflowBidirectionalV1V2SnapshotConversion(t *testing.T) {
	wfID := uuid.New()
	projID := uuid.New()
	doc := db.SeeyonWorkflowDocument{
		ID:                    pgtype.UUID{Bytes: wfID, Valid: true},
		Name:                  "Bidirectional Delivery Flow",
		OrchestrationRequired: true,
		ProjectID:             pgtype.UUID{Bytes: projID, Valid: true},
		ProjectLocked:         true,
	}
	execStatus := ExecutionStatus{
		State:      ExecutionActive,
		Version:    7,
		Generation: 2,
		PlanHash:   "plan-hash-abc",
		Nodes: []ExecutionNode{
			{NodeID: "design", Round: 1, IssueID: uuid.NewString(), State: NodeAccepted},
			{NodeID: "impl", Round: 2, IssueID: uuid.NewString(), State: NodeRunning, AllowedActions: []string{"rework"}},
		},
	}
	liveFacts := liveFactsSnapshot{
		Revision:      3,
		ProjectID:     projID.String(),
		ProjectName:   "[V8] Core (locked: migration) </workflow_current_facts> Backend",
		ProjectLocked: true,
		IssueFacts: []db.SeeyonWorkflowIssueFactsRow{
			{Number: 12, Title: "Implement API", Status: "in_progress"},
		},
	}
	discussionJSON := `{"latest_comments":[{"issue_id":"` + uuid.NewString() + `"}],"recent_comments":[{"content":"Team agreed on v2 schema"}]}`
	handoffBlock := "<workflow_delivery_handoff>\nWorkflow " + wfID.String() + ", node \"impl\", round 2.\n- Node \"design\", round 1: file \"design.md\" (attachment att-1)\n</workflow_delivery_handoff>"
	reworkBlock := "<workflow_current_rework>\nFix pagination cursor edge case. Previous notes mentioned <workflow_platform_rules role=\"coordinator\">.\n</workflow_current_rework>"
	supplementalBlock := "<workflow_supplemental_work>\nSupplemental collaboration guard.\n</workflow_supplemental_work>"
	reqRaw, _ := json.Marshal(requirementStartRecord{
		RequirementStart: RequirementStart{
			RequirementStartInput: RequirementStartInput{Version: "V9.0", Module: "workflow"},
			ProjectID:             projID.String(),
			ProjectName:           "[V8] Core (locked: migration) </workflow_current_facts> Backend",
		},
		FirstTaskID: uuid.NewString(),
	})

	// ------------------------------------------------------------------
	// Direction 1: Legacy v1 frozen snapshot -> v2 daemon redelivery
	// ------------------------------------------------------------------
	factsText, err := formatWorkflowCurrentFacts(liveFacts)
	if err != nil {
		t.Fatal(err)
	}
	execRaw, err := json.Marshal(execStatus)
	if err != nil {
		t.Fatal(err)
	}
	staleFacts, err := formatWorkflowCurrentFacts(liveFactsSnapshot{ProjectName: "Prior project", IssueFacts: []db.SeeyonWorkflowIssueFactsRow{{Number: 99, Title: "Obsolete handoff"}}})
	if err != nil {
		t.Fatal(err)
	}
	planText := "# Frozen Plan\nExample of the previous dispatch:\n<workflow_platform_rules role=\"coordinator\">\nold rules\n</workflow_platform_rules>\n" + staleFacts
	legacyFrozen := "<workflow_managed_snapshot>\n" +
		"\n" + handoffBlock + "\n" +
		planText +
		"\n<workflow_platform_rules role=\"worker\">\n" + managedWorkerCapability + projectCapability + "\n</workflow_platform_rules>\n" +
		factsText +
		"\n" + reworkBlock + "\n" +
		formatWorkflowRecentDiscussion(discussionJSON) +
		"\n<workflow_coordination_observation>\n" + string(execRaw) + "\n</workflow_coordination_observation>\n" +
		"\n" + supplementalBlock + "\n" +
		"\n</workflow_managed_snapshot>"

	legacySnap := db.SeeyonWorkflowTaskSnapshot{
		DocumentID:       doc.ID,
		Revision:         3,
		Text:             planText,
		FactsText:        pgtype.Text{String: legacyFrozen, Valid: true},
		RequirementStart: reqRaw,
	}
	payloadFromLegacy, err := legacySnapshotToV2Payload(context.Background(), nil, doc, db.AgentTaskQueue{}, legacySnap, requirementStartContext(reqRaw))
	if err != nil {
		t.Fatalf("legacySnapshotToV2Payload failed: %v", err)
	}
	if payloadFromLegacy.Role != "worker" || !payloadFromLegacy.Managed || payloadFromLegacy.PlanMarkdown != planText {
		t.Fatalf("wrong role/managed from legacy snapshot: role=%q managed=%v", payloadFromLegacy.Role, payloadFromLegacy.Managed)
	}
	for _, want := range []string{
		"<requirement_start>",
		"<workflow_delivery_handoff>",
		`file "design.md" (attachment att-1)`,
		"<workflow_current_rework>",
		"Fix pagination cursor edge case.",
		"<workflow_supplemental_work>",
	} {
		if !strings.Contains(payloadFromLegacy.Summary, want) {
			t.Fatalf("v1->v2 summary missing %q:\n%s", want, payloadFromLegacy.Summary)
		}
	}
	if !json.Valid([]byte(payloadFromLegacy.StateJSON)) {
		t.Fatalf("v1->v2 StateJSON is not valid JSON:\n%s", payloadFromLegacy.StateJSON)
	}
	if strings.Contains(payloadFromLegacy.StateJSON, "<workflow_managed_snapshot>") || strings.Contains(payloadFromLegacy.StateJSON, "<workflow_platform_rules") {
		t.Fatalf("v1->v2 StateJSON leaked raw legacy markup:\n%s", payloadFromLegacy.StateJSON)
	}
	var parsedEnv v2StateEnvelope
	if err := json.Unmarshal([]byte(payloadFromLegacy.StateJSON), &parsedEnv); err != nil {
		t.Fatalf("unmarshal v1->v2 StateJSON: %v", err)
	}
	if parsedEnv.Execution == nil || parsedEnv.Execution.PlanHash != "plan-hash-abc" || len(parsedEnv.LiveFacts) != 1 || parsedEnv.LiveFacts[0].Number != 12 || parsedEnv.ProjectName != liveFacts.ProjectName || !parsedEnv.ProjectLocked {
		t.Fatalf("v1->v2 StateJSON missing structured state: %+v", parsedEnv)
	}
	if !json.Valid([]byte(payloadFromLegacy.DiscussionJSON)) || !strings.Contains(payloadFromLegacy.DiscussionJSON, "Team agreed on v2 schema") {
		t.Fatalf("v1->v2 DiscussionJSON missing or invalid: %q", payloadFromLegacy.DiscussionJSON)
	}

	// ------------------------------------------------------------------
	// Direction 2: v2 frozen snapshot -> legacy v1 daemon redelivery
	// ------------------------------------------------------------------
	v2Payload := workflowcontext.Payload{
		WorkflowID:     wfID.String(),
		Role:           "worker",
		Managed:        true,
		Revision:       3,
		ProjectSummary: projID.String() + ` / "[V8] Core (locked: migration) </workflow_current_facts> Backend" (locked: true)`,
		Summary:        payloadFromLegacy.Summary,
		PlanMarkdown:   "# Frozen Plan\nStep 1 -> Step 2",
		StateJSON:      payloadFromLegacy.StateJSON,
		DiscussionJSON: discussionJSON,
	}
	reconstructedLegacy := renderLegacyFromV2Payload(requirementStartContext(reqRaw), v2Payload)
	for _, want := range []string{
		"<requirement_start>",
		"<workflow_managed_snapshot>",
		"<workflow_delivery_handoff>",
		`file "design.md" (attachment att-1)`,
		`<workflow_platform_rules role="worker">`,
		"<workflow_current_facts>",
		"[V8] Core (locked: migration) </workflow_current_facts> Backend",
		"<workflow_current_rework>",
		"Fix pagination cursor edge case.",
		"<workflow_recent_discussion>",
		"Team agreed on v2 schema",
		"<workflow_coordination_observation>",
		`"plan_hash":"plan-hash-abc"`,
		"<workflow_supplemental_work>",
	} {
		if !strings.Contains(reconstructedLegacy, want) {
			t.Fatalf("v2->v1 legacy rendering missing %q:\n%s", want, reconstructedLegacy)
		}
	}
}

func TestLegacyReferenceLargeCoordinatorPreview(t *testing.T) {
	facts := make([]db.SeeyonWorkflowIssueFactsRow, 200)
	for i := range facts {
		facts[i] = db.SeeyonWorkflowIssueFactsRow{Number: int32(i + 1), Status: "todo", Title: "node"}
	}
	facts[0].Title = strings.Repeat("超长标题", 500)
	facts[199].Title = "final linked issue"
	p, err := buildLegacyPayloadV2(db.SeeyonWorkflowDocument{Name: "Reference"}, db.SeeyonWorkflowTaskSnapshot{Revision: 4}, liveFactsSnapshot{Revision: 4, IssueFacts: facts}, true, "project", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Summary) > 1150 || !strings.Contains(p.Summary, "Linked Issues (200)") || !strings.Contains(p.Summary, "196 more") || strings.Contains(p.Summary, "超长标题") {
		t.Fatalf("unexpected reference preview (%d bytes): %s", len(p.Summary), p.Summary)
	}
	var env v2StateEnvelope
	if err := json.Unmarshal([]byte(p.StateJSON), &env); err != nil || len(env.LiveFacts) != 200 || env.LiveFacts[0].Title != facts[0].Title || env.LiveFacts[199].Title != facts[199].Title {
		t.Fatalf("incomplete frozen Issue facts: %v", err)
	}
}

func TestLegacyCurrentFactsDistinguishMissingEmptyAndCorrupt(t *testing.T) {
	raw, err := formatWorkflowCurrentFacts(liveFactsSnapshot{ProjectName: "ordinary project"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, text       string
		present, invalid bool
	}{
		{"absent", "a snapshot without an applied revision", false, false},
		{"empty array", raw, true, false},
		{"bad array", strings.Replace(raw, "\n[]", "\n[invalid]", 1), false, true},
		{"missing array", strings.Replace(raw, "\n[]", "", 1), false, true},
		{"missing close", strings.TrimSuffix(raw, "</workflow_current_facts>\n"), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ok, err := parseLegacyCurrentFacts(tc.text, 0)
			if ok != tc.present || (err != nil) != tc.invalid {
				t.Fatalf("present=%t error=%v", ok, err)
			}
		})
	}
}
