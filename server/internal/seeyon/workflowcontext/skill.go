package workflowcontext

import "strings"

// SkillFile represents one supporting file inside the on-demand seeyon-workflow skill.
type SkillFile struct {
	Path    string
	Content string
}

// Skill represents the task-scoped seeyon-workflow skill materialized only on
// workflow-bound tasks so static rules stay out of per-turn user prompts.
type Skill struct {
	Name        string
	Description string
	Content     string
	Files       []SkillFile
}

const workflowInvariants = `## Always-on Invariants

1. Read current workflow state (` + "`multica workflow execution get <id> --output json`" + ` or ` + "`multica workflow get <id> --output json`" + `) before mutating plan/execution state.
2. Never fabricate deliverables, acceptance evidence, or process-stop verification.
3. Keep raw UUIDs and internal diagnostics out of member-facing prose unless asked; use ` + "`[KEY-1](mention://issue/<uuid>)`" + ` for Issue links.
`

// BuildSkill constructs the on-demand seeyon-workflow skill matching whether
// the active workflow uses server-managed orchestration or legacy reference mode.
func BuildSkill(managed bool) Skill {
	coordinatorBody := strings.TrimSpace(LegacyCoordinatorCapability) + "\n\n" + strings.TrimSpace(ProjectCapability) + "\n"
	workerBody := strings.TrimSpace(LegacyWorkerCapability) + "\n\n" + strings.TrimSpace(ProjectCapability) + "\n"
	if managed {
		coordinatorBody = strings.TrimSpace(ManagedCoordinatorCapability) + "\n\n" + strings.TrimSpace(ProjectCapability) + "\n"
		workerBody = strings.TrimSpace(ManagedWorkerCapability) + "\n\n" + strings.TrimSpace(ProjectCapability) + "\n"
	}
	skillMD := `---
name: seeyon-workflow
description: Seeyon workflow coordination, worker delivery, and recovery contracts. Load before editing a workflow plan or running multica workflow commands.
---

# Seeyon Workflow Rules

Read only the reference matching your role for this turn:

- ` + "`references/coordinator.md`" + ` — workflow planning, confirmation, plan updates, node acceptance, rework, retry, pause/resume, and read-after-write verification.
- ` + "`references/worker.md`" + ` — assigned node delivery, review submission, parent coordinator mention, and participant workflow controls.
- ` + "`references/recovery.md`" + ` — execution authorization transfer and verified stop reconciliation (` + "`--confirmed-stop`" + `).

` + workflowInvariants
	files := []SkillFile{
		{Path: "references/coordinator.md", Content: "# Coordinator Workflow Rules\n\n" + coordinatorBody},
		{Path: "references/worker.md", Content: "# Worker Workflow Rules\n\n" + workerBody},
		{Path: "references/recovery.md", Content: "# Workflow Recovery Rules\n\n" + strings.TrimSpace(ManagedRecoveryCapability) + "\n"},
	}
	return Skill{
		Name:        SkillName,
		Description: "Seeyon workflow coordination, worker delivery, and recovery contracts.",
		Content:     skillMD,
		Files:       files,
	}
}
