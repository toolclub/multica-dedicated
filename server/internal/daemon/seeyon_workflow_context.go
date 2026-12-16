package daemon

import (
	"fmt"
	"log/slog"
	"path"
	"strings"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
)

// attachSeeyonWorkflowSkill adds the task-scoped on-demand `seeyon-workflow`
// skill ONLY to workflow-bound tasks so static platform rules stay out of
// ordinary tasks and out of every per-turn user prompt.
func attachSeeyonWorkflowSkill(task *Task) {
	if task == nil || task.SeeyonWorkflow == nil || task.Agent == nil {
		return
	}
	for _, existing := range task.Agent.Skills {
		if strings.EqualFold(existing.Name, workflowcontext.SkillName) {
			return
		}
	}
	built := workflowcontext.BuildSkill(task.SeeyonWorkflow.Managed)
	files := make([]SkillFileData, 0, len(built.Files))
	for _, f := range built.Files {
		files = append(files, SkillFileData{
			Path:    f.Path,
			Content: f.Content,
		})
	}
	task.Agent.Skills = append(task.Agent.Skills, SkillData{
		ID:          workflowcontext.SkillName,
		Source:      workflowcontext.SkillSource,
		Name:        built.Name,
		Description: built.Description,
		Content:     built.Content,
		Files:       files,
	})
}

// prepareSeeyonWorkflowContext materializes heavy workflow plan/state/discussion
// blobs into task-local sidecar files (tracked for local_directory and
// LocalWorktree cleanup) and builds the compact per-turn workflow summary.
func prepareSeeyonWorkflowContext(env *execenv.Environment, task *Task, logger *slog.Logger) {
	if task == nil || task.SeeyonWorkflow == nil {
		return
	}
	payload := *task.SeeyonWorkflow
	task.workflowHandoffPath = ""
	if task.streamTaskContext {
		task.SeeyonWorkflowContext = workflowcontext.RenderStreamedTurnContext(payload)
		return
	}
	var materialized *workflowcontext.Materialized
	if env != nil {
		relDir, err := execenv.WriteTaskSidecarFiles(env, workflowcontext.SidecarDir, payload.SidecarFiles())
		if err != nil {
			if logger != nil {
				logger.Warn("seeyon workflow sidecar materialization failed; continuing with summary only",
					"task_id", task.ID, "workflow_id", payload.WorkflowID, "error", err)
			}
		} else if relDir != "" {
			materialized = payload.Paths(relDir)
			task.workflowHandoffPath = path.Join(relDir, workflowcontext.HandoffFile)
		}
	}
	task.SeeyonWorkflowContext = workflowcontext.RenderTurnContext(payload, materialized)
	if materialized == nil {
		var recovery strings.Builder
		fmt.Fprintf(&recovery, "Workflow snapshot files are unavailable for this turn. Discard previously read workflow files. Read the live plan with `multica workflow get %s --output json`. ", payload.WorkflowID)
		if payload.Managed {
			fmt.Fprintf(&recovery, "Read current rounds and linked Issues with `multica workflow execution get %s --output json`. ", payload.WorkflowID)
		}
		if task.IssueID != "" {
			fmt.Fprintf(&recovery, "Inspect `multica issue get %s --output json` and the relevant upstream Issue threads. ", task.IssueID)
		}
		recovery.WriteString("Live evidence may differ from the frozen dispatch snapshot. Report any missing evidence before making a decision that depends on it.\n")
		task.SeeyonWorkflowContext += recovery.String()
	}
}

func seeyonWorkflowTurnContext(task Task) string {
	w := task.SeeyonWorkflow
	if w == nil || task.streamTaskContext || task.SeeyonWorkflowContext == "" {
		return task.turnContext.Block("workflow handoff", task.SeeyonWorkflowContext)
	}
	reminder := task.SeeyonWorkflowContext
	dir := ""
	if task.workflowHandoffPath != "" {
		dir = path.Dir(task.workflowHandoffPath)
		reminder = "\nCurrent workflow handoff: `" + task.workflowHandoffPath + "` (scope, round and evidence).\n" + workflowcontext.ArtifactReadHint
	}
	block := task.turnContext.BlockWithReminder("workflow handoff", task.SeeyonWorkflowContext, reminder, w.WorkflowID)
	var changes strings.Builder
	var versions []string
	for _, f := range []struct{ name, content string }{
		{"plan.md", w.PlanMarkdown},
		{"state.json", w.StateJSON},
		{"discussion.json", w.DiscussionJSON},
	} {
		content := f.content
		if strings.TrimSpace(content) == "" {
			content = ""
		}
		rev, changed := task.turnContext.FileRevision("workflow file "+f.name, content)
		if rev != "" {
			versions = append(versions, f.name+"@"+rev)
		}
		if changed {
			switch {
			case rev == "":
				fmt.Fprintf(&changes, "Removed workflow file: %s. Discard its previous contents.\n", f.name)
			case dir != "":
				fmt.Fprintf(&changes, "Changed workflow file: `%s` (SHA-256 prefix %s). Read its current contents before reusing an earlier round, decision or artifact.\n", path.Join(dir, f.name), rev)
			default:
				fmt.Fprintf(&changes, "Changed workflow file: %s (SHA-256 prefix %s), unavailable on disk.\n", f.name, rev)
			}
		}
	}
	if changes.Len() == 0 && block == task.SeeyonWorkflowContext && len(versions) > 0 {
		fmt.Fprintf(&changes, "Workflow file versions (SHA-256 prefixes): %s.\n", strings.Join(versions, ", "))
	}
	if task.turnContext != nil {
		task.turnContext.Bytes["workflow files"] = changes.Len()
	}
	return block + changes.String()
}
