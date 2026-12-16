package daemon

import (
	"os"
	"path/filepath"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

const inPlaceBriefFilename = "runtime-brief.md"

func (task *Task) prepareRuntimeBrief(env *execenv.Environment, provider string, ctx execenv.TaskContextForEnv, taskTempDir string, verified bool) (string, error) {
	brief, err := env.RuntimeBrief(provider, ctx, task.streamTaskContext)
	if err != nil || (!env.LocalDirectory && !task.streamTaskContext) {
		return brief, err
	}
	task.inPlaceRuntimeBrief = brief
	task.inPlaceBriefOnDisk = false
	if verified && !task.streamTaskContext {
		// The full text remains available after native transcript compaction.
		// This directory is released with the task and mounted read-only in a jail.
		dir := filepath.Join(taskTempDir, "context")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return brief, err
		}
		if err := os.WriteFile(filepath.Join(dir, inPlaceBriefFilename), []byte(brief), 0600); err != nil {
			return brief, err
		}
		task.contextDir = dir
		task.inPlaceBriefOnDisk = true
	}
	return brief, nil
}

func (task Task) inPlaceBriefBlock() string {
	brief := task.inPlaceRuntimeBrief
	if brief != "" {
		brief = "Multica instructions for this task:\n" + brief + "\n\n"
	}
	// A custom or remote executable, or a failed recovery-file write, must
	// still receive the complete instructions even on a native resume.
	reminder := brief
	if task.inPlaceBriefOnDisk {
		reminder = "If task instructions need restoring, read runtime-brief.md in the current task context directory.\n\n"
		brief += reminder
	}
	return task.turnContext.BlockWithReminder("task brief", brief, reminder)
}
