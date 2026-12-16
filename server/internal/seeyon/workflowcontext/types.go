// Package workflowcontext defines the portable, DB-free wire contract, static
// on-demand skill content, and compact turn rendering for Seeyon workflows.
package workflowcontext

import (
	"fmt"
	"path"
	"strings"
)

const (
	SkillName        = "seeyon-workflow"
	SkillSource      = "seeyon-workflow"
	SidecarDir       = ".multica/workflow"
	HandoffFile      = "handoff.md"
	ArtifactReadHint = "When consuming a delivery, reopen the artifact and check any version or digest in its upstream receipt.\n"
)

// Payload carries compact per-turn workflow guidance alongside optional heavy
// plan/state/discussion blobs that the daemon materializes as sidecar files.
type Payload struct {
	WorkflowID     string `json:"workflow_id"`
	Role           string `json:"role"` // "coordinator" or "worker"
	Managed        bool   `json:"managed,omitempty"`
	NeedsRecovery  bool   `json:"needs_recovery,omitempty"`
	Revision       int32  `json:"revision,omitempty"`
	ProjectSummary string `json:"project_summary,omitempty"`
	Summary        string `json:"summary"`
	PlanMarkdown   string `json:"plan_markdown,omitempty"`
	StateJSON      string `json:"state_json,omitempty"`
	DiscussionJSON string `json:"discussion_json,omitempty"`
}

// Materialized records the task-local sidecar paths written by the daemon.
type Materialized struct {
	Dir            string
	PlanPath       string
	StatePath      string
	DiscussionPath string
}

// Paths returns the files present for this payload, relative to dir.
func (p Payload) Paths(dir string) *Materialized {
	m := &Materialized{Dir: dir}
	if strings.TrimSpace(p.PlanMarkdown) != "" {
		m.PlanPath = path.Join(dir, "plan.md")
	}
	if strings.TrimSpace(p.StateJSON) != "" {
		m.StatePath = path.Join(dir, "state.json")
	}
	if strings.TrimSpace(p.DiscussionJSON) != "" {
		m.DiscussionPath = path.Join(dir, "discussion.json")
	}
	return m
}

// SidecarFiles returns the filename-to-bytes map to materialize under SidecarDir.
func (p Payload) SidecarFiles() map[string][]byte {
	// A resumed provider can compact its transcript without changing its
	// session ID. Store the same role, scope and evidence as the cold turn.
	files := map[string][]byte{HandoffFile: []byte("Snapshot files below are relative to this handoff file.\n" + RenderTurnContext(p, p.Paths(".")))}
	if strings.TrimSpace(p.PlanMarkdown) != "" {
		files["plan.md"] = []byte(p.PlanMarkdown)
	}
	if strings.TrimSpace(p.StateJSON) != "" {
		files["state.json"] = []byte(p.StateJSON)
	}
	if strings.TrimSpace(p.DiscussionJSON) != "" {
		files["discussion.json"] = []byte(p.DiscussionJSON)
	}
	return files
}

// RenderTurnContext produces the compact per-turn workflow context block for
// the user message, pointing at on-demand skill references and sidecar files
// instead of repeating static rules and full JSON payloads on every turn.
func RenderTurnContext(p Payload, m *Materialized) string {
	var b strings.Builder
	b.WriteString("\n<seeyon_workflow_context role=\"")
	b.WriteString(p.Role)
	b.WriteString("\">\n")
	if strings.TrimSpace(p.Summary) != "" {
		b.WriteString(strings.TrimSpace(p.Summary))
		b.WriteString("\n")
	}
	if m != nil && (m.PlanPath != "" || m.StatePath != "" || m.DiscussionPath != "") {
		b.WriteString("\nWorkflow details on disk (read on demand; do not commit these sidecar files):\n")
		if m.PlanPath != "" {
			fmt.Fprintf(&b, "- Full plan text: `%s`\n", m.PlanPath)
		}
		if m.StatePath != "" {
			fmt.Fprintf(&b, "- Full execution state & issue facts JSON: `%s`\n", m.StatePath)
		}
		if m.DiscussionPath != "" {
			fmt.Fprintf(&b, "- Recent cross-node discussion JSON: `%s`\n", m.DiscussionPath)
		}
	}
	b.WriteString(ArtifactReadHint)
	ref := "references/worker.md"
	if p.Role == "coordinator" {
		ref = "references/coordinator.md"
	}
	fmt.Fprintf(&b, "\nBefore running workflow mutation commands (`multica workflow ...`), load the `%s` skill and read `%s`", SkillName, ref)
	if p.NeedsRecovery {
		b.WriteString(" and `references/recovery.md`")
	}
	b.WriteString(".\n</seeyon_workflow_context>\n\n")
	return b.String()
}

// RenderStreamedTurnContext delivers the claim's frozen data when the provider
// has no proven access to the daemon's workdir or installed workflow skill.
func RenderStreamedTurnContext(p Payload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n<seeyon_workflow_context role=%q>\n%s\n", p.Role, p.Summary)
	b.WriteString(ArtifactReadHint)
	b.WriteString(workflowInvariants)
	b.WriteString("The named sections below are the current dispatch snapshot and rules. Use them in place of files; discard snapshot sections from earlier runs.\n")
	for _, section := range []struct{ name, text string }{
		{"plan.md", p.PlanMarkdown},
		{"state.json", p.StateJSON},
		{"discussion.json", p.DiscussionJSON},
	} {
		if section.text != "" {
			fmt.Fprintf(&b, "\n[%s, %d bytes]\n%s\n", section.name, len(section.text), section.text)
		}
	}
	roleFile := "references/worker.md"
	if p.Role == "coordinator" {
		roleFile = "references/coordinator.md"
	}
	for _, file := range BuildSkill(p.Managed).Files {
		if file.Path == roleFile || (p.NeedsRecovery && file.Path == "references/recovery.md") {
			fmt.Fprintf(&b, "\n[%s]\n%s", file.Path, file.Content)
		}
	}
	b.WriteString("\n</seeyon_workflow_context>\n\n")
	return b.String()
}
