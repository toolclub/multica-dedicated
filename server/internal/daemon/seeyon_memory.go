package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
)

func prepareSeeyonMemory(ctx context.Context, task *Task, env *execenv.Environment, daemonID, taskTempDir string) error {
	if task.SeeyonMemory == nil {
		return nil
	}
	b := *task.SeeyonMemory
	if err := agentmemory.Validate(b, task.WorkspaceID, task.AgentID, task.ID); err != nil {
		return err
	}
	root := env.WorkDir
	location := "execution"
	// Task worktrees are automatically committed at finalization. Keep runtime
	// memory outside that tree so it never becomes a source change.
	if env.LocalWorktree != nil {
		root = env.RootDir
	}
	if b.Root != "" {
		assignment, err := findLocalDirectoryAssignment(task.ProjectResources, daemonID)
		if err != nil {
			return err
		}
		if assignment == nil || assignment.UsesWorktree() {
			return errors.New("agent_memory_workspace_binding_mismatch")
		}
		bound, err := filepath.EvalSymlinks(b.Root)
		if err != nil {
			return err
		}
		actual, err := filepath.EvalSymlinks(assignment.AbsPath)
		if err != nil {
			return err
		}
		if bound != actual {
			return errors.New("agent_memory_workspace_binding_mismatch")
		}
		if err := validateLocalPath(actual); err != nil {
			return err
		}
		root = actual
		location = "workspace"
	}
	// Even an in-place checkout or a previously reused managed workdir may
	// host tasks from different people. Only explicit library sync publishes
	// the owner's private files there; automatic delivery lasts for one run.
	private := b.HasPrivateEntries()
	if private {
		root = taskTempDir
		location = "execution"
	}
	delivery, err := agentmemory.Materialize(ctx, root, b)
	if err != nil && !private && env.RootDir != "" && filepath.Clean(env.RootDir) != filepath.Clean(root) && ctx.Err() == nil {
		// User-owned/tracked/blocked workspace files stay untouched. This run can
		// still use its authorized guidance from the private execution directory.
		delivery, err = agentmemory.Materialize(ctx, env.RootDir, b)
		if err == nil {
			location = "execution"
			delivery.Warnings = append(delivery.Warnings, "Workspace memory could not be safely updated; this run uses a private execution snapshot. Existing workspace files were preserved.")
		}
	}
	if err != nil {
		return fmt.Errorf("prepare agent memory: %w", err)
	}
	task.SeeyonMemoryLocation = location
	task.SeeyonMemoryContext = delivery.Instructions
	task.SeeyonMemoryIndexPath = delivery.IndexPath
	task.SeeyonMemoryRunRoot = filepath.Dir(delivery.IndexPath)
	task.SeeyonMemoryWarnings = append([]string(nil), delivery.Warnings...)
	if len(delivery.Warnings) > 0 {
		task.SeeyonMemoryContext += "Memory synchronization notice: " + strings.Join(delivery.Warnings, "; ") + "\n"
	}
	task.SeeyonMemoryRelease = delivery.Release
	return nil
}

func (d *Daemon) acknowledgeSeeyonMemory(ctx context.Context, task Task) error {
	return d.acknowledgeSeeyonMemoryWithSchedule(ctx, task, []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second})
}

func (d *Daemon) acknowledgeSeeyonMemoryWithSchedule(ctx context.Context, task Task, delays []time.Duration) error {
	if task.SeeyonMemory == nil {
		return nil
	}
	if task.SeeyonMemoryContext == "" {
		return errors.New("agent_memory_not_materialized")
	}
	token, err := taskScopedAuthToken(task)
	if err != nil {
		return err
	}
	for attempt := 0; attempt <= len(delays); attempt++ {
		var result struct {
			Delivered bool `json:"delivered"`
		}
		requestCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err = d.client.postJSONWithToken(requestCtx, "/api/seeyon/agents/memory/runs/"+task.ID+"/delivered", token, map[string]string{"checksum": task.SeeyonMemory.Checksum, "delivery_location": task.SeeyonMemoryLocation}, &result)
		cancel()
		if err == nil {
			if !result.Delivered {
				return errors.New("agent_memory_receipt_invalid")
			}
			return nil
		}
		var request *requestError
		if errors.As(err, &request) && request.StatusCode < 500 && request.StatusCode != http.StatusTooManyRequests && request.StatusCode != http.StatusRequestTimeout {
			return err
		}
		if attempt < len(delays) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delays[attempt]):
			}
		}
	}
	return fmt.Errorf("agent memory receipt unavailable: %w", err)
}

// Receipt delivery is observational: a transport outage must not kill a task
// whose memory has already been verified. Its lifetime follows this run.
func (d *Daemon) reportSeeyonMemory(ctx context.Context, task Task, logger *slog.Logger) context.CancelFunc {
	ctx, cancel := context.WithCancel(ctx)
	if task.SeeyonMemory == nil {
		return cancel
	}
	go func() {
		if err := d.acknowledgeSeeyonMemory(ctx, task); err != nil && ctx.Err() == nil {
			logger.Warn("agent memory receipt remains unconfirmed", "task_id", task.ID, "error", err)
		}
	}()
	return cancel
}

func seeyonMemoryUsesCompactResume(task Task) bool {
	// A stream-only wrapper cannot restore omitted instructions from local files.
	resumed := !task.streamTaskContext && task.PriorSessionID != "" && !task.PriorSessionResumeUnavailable
	return resumed && task.SeeyonMemory != nil && task.SeeyonMemoryRunRoot != "" && task.SeeyonMemoryPrior != nil && task.SeeyonMemoryPrior.ContentChecksum != ""
}

// Native harnesses may compact their context between otherwise successful turns.
// When resuming a session whose prior turn already received a verified snapshot,
// emit a compact checksum reminder or delta instead of repeating up to 32 KiB
// of unchanged rules every turn; cold starts and dropped resumes still receive
// the full guidance.
func seeyonMemoryTurnContext(task Task) string {
	if seeyonMemoryUsesCompactResume(task) {
		text := agentmemory.ResumedInstructions(*task.SeeyonMemory, task.SeeyonMemoryRunRoot, task.SeeyonMemoryPrior)
		if len(task.SeeyonMemoryWarnings) > 0 {
			text += "Memory synchronization notice: " + strings.Join(task.SeeyonMemoryWarnings, "; ") + "\n"
		}
		return text
	}
	return task.SeeyonMemoryContext
}
