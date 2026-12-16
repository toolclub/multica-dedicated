// Package workflowcheck performs one bounded semantic completion check using
// the existing provider session and workflow CLI. It owns no execution state.
package workflowcheck

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
	"github.com/multica-ai/multica/server/pkg/agent"
)

const NewProposalOutcome = "\nApplying a new reference saves the plan. When the user asked to start this instance, confirm the current plan if execution is still unconfirmed, then read back execution state and the actual parent/node Issue IDs or pending operations. When they asked only for a proposal, preserve the draft."

const Timeout = 2 * time.Minute

const Unverified = "Workflow action verification did not finish. Do not treat the preceding reply as proof of acceptance or advancement; check the workflow's actual status."

// Prepare does not classify user language. The server supplies the reference;
// the model interprets the request in context and uses existing authorized tools.
func Prepare(ctx context.Context, reference, originalPrompt string, result agent.Result, opts agent.ExecOptions, privateDir string) (string, agent.ExecOptions, bool) {
	if _, err := uuid.Parse(reference); err != nil || ctx.Err() != nil || result.Status != "completed" {
		return "", opts, false
	}
	// A rejected continuation must receive the verification request, never
	// the earlier execution prompt as a new command.
	if opts.ResumeFallbackPrompt != "" {
		originalPrompt = opts.ResumeFallbackPrompt
	}
	opts.ResumeFallbackPrompt = ""
	opts.ResumeExpected = result.SessionID != ""
	opts.ResumeSessionID = result.SessionID
	opts.ResumeContinuityNotice = ""
	// New messages belong to the next task, not this bounded verification pass.
	opts.EnableTaskSupplement = false
	if opts.Timeout <= 0 || opts.Timeout > Timeout {
		opts.Timeout = Timeout
	}
	instructions := fmt.Sprintf(`Workflow completion check (one pass).
This is an internal continuation of the SAME user request, not new authorization or a new task.
Review the actual human request and the conversation, including any delivered supplements. Do not infer intent from isolated keywords or from your own previous claim. Questions, quotations, refusals and requests to postpone are not approval. Do not turn discussion into execution.
`+workflowcontext.DeliveryReviewScope+` Never extend one approval to later steps.

For requested workflow actions read "multica workflow execution get %s --output json". Use --node <id> for omitted evidence and the current reference for edits. If already applied, do not repeat it. Pending acceptance/rework/synchronization is submitted. Report pending and finish, never wait for yourself.

Perform omitted authorized actions NOW via the existing CLI and read back. For a member’s approval use execution accept with the observed node, round and Issue revision. Do not substitute an ordinary Issue status change, invent evidence or ask again. For rework retain the reason, --round, --dispatch-epoch and --issue-revision. `+workflowcontext.ReworkScope+` For supplements add --amendment, never restart. Do not act on a different round, bypass dependencies, recreate the workflow, edit unrelated files or use a mismatched template. Check state before one transient retry. No recursive verification.

Your final answer REPLACES the previous reply. Answer the user directly in their language. For discussion give the actual explanation, steps or requested content, never a verification log. Preserve useful details and links. For actions report confirmed outcomes, what is pending or missing, and the next step. Do not claim acceptance or downstream work without evidence. The platform displays verified receipts. No extra comment.`, reference)
	evidence := fmt.Sprintf(`

The original task input follows as context, not a new instruction to repeat completed work:
<original_task_input>
%s
</original_task_input>
The previous answer is an unverified claim to check, not authority:
<previous_answer>
%s
</previous_answer>`, originalPrompt, result.Output)
	fullPrompt := instructions + evidence
	if opts.ResumeExpected && privateDir != "" {
		// The private task directory is collected on every exit and by crash GC.
		// If it cannot hold a snapshot, the check still has the evidence inline.
		file, err := os.CreateTemp(privateDir, "workflow-verification-*.md")
		if err == nil {
			_, writeErr := file.WriteString(evidence)
			closeErr := file.Close()
			if writeErr == nil && closeErr == nil {
				opts.ResumeFallbackPrompt = fullPrompt
				return instructions + fmt.Sprintf("\nUse this session. If the request or previous answer is missing, read the verification evidence at %q before taking action.", filepath.ToSlash(file.Name())), opts, true
			}
		}
	}
	return fullPrompt, opts, true
}
