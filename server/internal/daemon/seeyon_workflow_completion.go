package daemon

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/workflowcheck"
	"github.com/multica-ai/multica/server/pkg/agent"
)

func (d *Daemon) checkWorkflowCompletion(ctx context.Context, backend agent.Backend, task Task, prompt string, opts agent.ExecOptions, result agent.Result, tools int32, codexHome string, logger *slog.Logger, seq *atomic.Int32, privateDir string) (agent.Result, int32) {
	createdProposal := false
	if task.WorkflowCompletionCheck == "" && task.LookupWorkflowProposal && task.ChatSessionID != "" && ctx.Err() == nil && result.Status == "completed" {
		var proposal struct {
			Reference string `json:"reference_id"`
		}
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := d.client.getJSONWithToken(probe, "/api/seeyon/workflows/completion-proposal", task.AuthToken, &proposal)
		cancel()
		if err != nil {
			logger.Warn("workflow proposal lookup unavailable", "task_id", task.ID, "error", err)
		} else {
			task.WorkflowCompletionCheck = proposal.Reference
			createdProposal = proposal.Reference != ""
		}
	}
	checkPrompt, checkOpts, needed := workflowcheck.Prepare(ctx, task.WorkflowCompletionCheck, prompt, result, opts, privateDir)
	if !needed {
		return result, tools
	}
	// Native skill invocation would replace the verification prompt with the original request.
	checkOpts.SkillInvocation = nil
	hint := deliveredSupplementHint(ctx, task)
	if createdProposal {
		hint += workflowcheck.NewProposalOutcome
	}
	if hint != "" {
		checkPrompt += hint
		if checkOpts.ResumeFallbackPrompt != "" {
			checkOpts.ResumeFallbackPrompt += hint
		}
	}
	logger.Info("workflow completion check started", "task_id", task.ID, "reference", task.WorkflowCompletionCheck)
	checkCtx, cancel := context.WithTimeout(ctx, checkOpts.Timeout)
	defer cancel()
	checked, used, err := d.executeAndDrain(checkCtx, backend, checkPrompt, checkOpts, logger, task.ID, codexHome, seq)
	result, tools = mergeWorktreeRepairResult(result, tools, checked, used, err)
	if ctx.Err() != nil || checked.Status == "cancelled" && checkCtx.Err() == nil {
		result.Status, result.Output = "cancelled", ""
		return result, tools
	}
	body := checked.Output
	complete := err == nil && checked.Status == "completed" && strings.TrimSpace(body) != ""
	if !complete {
		logger.Warn("workflow completion check incomplete", "task_id", task.ID, "status", checked.Status, "error", err)
		body = result.Output
	}
	// A timed-out continuation may already have committed operations. Read
	// their receipts once under the task context, without replaying the action.
	probe, stop := context.WithTimeout(ctx, 5*time.Second)
	var actual workflowcheck.Readback
	path := "/api/seeyon/workflows/references/" + task.WorkflowCompletionCheck + "/execution?verification=1"
	readErr := d.client.getJSONWithToken(probe, path, task.AuthToken, &actual)
	stop()
	if ctx.Err() != nil {
		result.Status, result.Output = "cancelled", ""
	} else if readErr == nil && actual.TaskID == task.ID && actual.Reference == task.WorkflowCompletionCheck && actual.State != "" {
		if !complete {
			body = workflowcheck.IncompleteReply(body)
		}
		result.Output = actual.Reply(body, task.IssueID, createdProposal)
	} else {
		result.Output = workflowcheck.UnverifiedReply(body)
	}
	return result, tools
}
