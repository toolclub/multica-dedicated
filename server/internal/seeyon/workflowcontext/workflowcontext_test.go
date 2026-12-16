package workflowcontext

import (
	"strings"
	"testing"
)

func TestBuildSkillIncludesAllReferencesAndMatchesMode(t *testing.T) {
	managed := BuildSkill(true)
	if managed.Name != SkillName || len(managed.Files) != 3 {
		t.Fatalf("unexpected managed skill shape: %+v", managed)
	}
	if !strings.Contains(managed.Files[0].Content, "Server-managed workflow collaboration") || !strings.Contains(managed.Files[0].Content, DeliveryReviewScope) {
		t.Fatal("managed coordinator reference missing managed rules")
	}
	if strings.Count(managed.Files[0].Content, ReworkScope) != 1 {
		t.Fatal("coordinator must distinguish the rework target from preserving downstream progress")
	}
	if !strings.Contains(managed.Files[1].Content, "Server-managed workflow worker") {
		t.Fatal("managed worker reference missing managed rules")
	}
	for _, file := range managed.Files[:2] {
		if !strings.Contains(file.Content, "already delivered by the platform") {
			t.Fatal("preserve missing constraints without asking for another scope relay")
		}
	}
	if !strings.Contains(managed.Files[2].Content, "--confirmed-stop") {
		t.Fatal("recovery reference missing confirmed-stop contract")
	}

	legacy := BuildSkill(false)
	if !strings.Contains(legacy.Files[0].Content, "Parallel planning:") {
		t.Fatal("legacy coordinator reference missing reference rules")
	}
	if !strings.Contains(legacy.Files[1].Content, "inherited, read-only reference") {
		t.Fatal("legacy worker reference missing reference rules")
	}
}

func TestRenderTurnContextIsCompactAndPointsToSidecarsAndSkill(t *testing.T) {
	p := Payload{
		WorkflowID:     "wf-123",
		Role:           "worker",
		Managed:        true,
		NeedsRecovery:  false,
		Summary:        "Workflow: Demo (wf-123) | role: worker",
		PlanMarkdown:   strings.Repeat("Large plan text.\n", 500),
		StateJSON:      `{"nodes":[]}`,
		DiscussionJSON: `{"recent_comments":[]}`,
	}
	files := p.SidecarFiles()
	if len(files) != 4 {
		t.Fatalf("expected 4 sidecar files, got %d", len(files))
	}
	rendered := RenderTurnContext(p, &Materialized{
		Dir:            ".multica/workflow",
		PlanPath:       ".multica/workflow/plan.md",
		StatePath:      ".multica/workflow/state.json",
		DiscussionPath: ".multica/workflow/discussion.json",
	})
	if strings.Contains(rendered, "Large plan text.") {
		t.Fatal("rendered turn context must not inline plan markdown")
	}
	for _, want := range []string{
		`<seeyon_workflow_context role="worker">`,
		".multica/workflow/plan.md",
		".multica/workflow/state.json",
		".multica/workflow/discussion.json",
		"`seeyon-workflow`",
		"`references/worker.md`",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered turn context missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "references/recovery.md") {
		t.Fatal("recovery reference should only be highlighted when NeedsRecovery is true")
	}

	p.Role = "coordinator"
	p.NeedsRecovery = true
	coordRendered := RenderTurnContext(p, nil)
	if !strings.Contains(coordRendered, "`references/coordinator.md` and `references/recovery.md`") {
		t.Fatalf("coordinator recovery turn context missing expected references:\n%s", coordRendered)
	}
}
