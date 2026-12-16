package daemon

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/agentapps"
	"github.com/multica-ai/multica/server/internal/seeyon/promptcontext"
	"github.com/multica-ai/multica/server/pkg/agent"
)

// The daemon has already written these exact skills. Use their existing
// files for overflow instead of copying large bodies into a single argument.
func budgetSelectedSkillBodies(skills []agent.ExplicitSkill) {
	fields := make([]promptcontext.Field, len(skills))
	byDir := make(map[string]*agent.ExplicitSkill, len(skills))
	for i, skill := range skills {
		fields[i] = promptcontext.Field{Name: skill.Directory, Text: skill.Body}
		byDir[skill.Directory] = &skills[i]
	}
	for _, field := range promptcontext.Overflow(fields) {
		byDir[field.Name].Body = "Read and apply the full selected skill from " + filepath.Join(field.Name, "SKILL.md") + " before acting."
	}
}

// Keep the original comments for reply routing. Only their presentation changes.
func budgetTaskContext(tempDir string, task *Task, ctx *execenv.TaskContextForEnv, provider string, custom bool) error {
	if task.streamTaskContext {
		// The wrapper may forward only protocol input. Include even small rules:
		// neither the generated brief nor an overflow file is then readable.
		var b strings.Builder
		for _, field := range []struct {
			name string
			text *string
		}{
			{"system-instructions.md", &ctx.SystemInstructions},
			{"agent-instructions.md", &ctx.AgentInstructions},
			{"workspace.md", &ctx.WorkspaceContext},
			{"project.md", &ctx.ProjectDescription},
		} {
			if *field.text == "" {
				continue
			}
			fmt.Fprintf(&b, "\n[%s, %d bytes]\n%s\n", field.name, len(*field.text), *field.text)
			*field.text = "Apply the " + field.name + " section supplied in the current turn."
		}
		task.streamedGuidance = b.String()
		return nil
	}
	fields := []promptcontext.Field{
		{Name: "trigger-comment.md", Text: task.TriggerCommentContent},
		{Name: "trigger.json", Text: string(task.AutopilotTriggerPayload)},
	}

	if len(task.CoalescedComments) > 0 {
		data, err := json.Marshal(task.CoalescedComments)
		if err != nil {
			return err
		}
		fields = append(fields, promptcontext.Field{Name: "comments.json", Text: string(data)})
	}
	if targets := commentReplyThreads(*task); len(targets) >= 2 {
		fields = append(fields, promptcontext.Field{Name: "reply-targets.md", Text: execenv.BuildMultiThreadCommentReplyInstructions(task.IssueID, targets, taskIsSquadLeader(*task))})
	}
	fields = append(fields,
		promptcontext.Field{Name: "agent-instructions.md", Text: ctx.AgentInstructions},
		promptcontext.Field{Name: "workspace.md", Text: ctx.WorkspaceContext},
		promptcontext.Field{Name: "project.md", Text: ctx.ProjectDescription},
	)
	if custom && (provider == "antigravity" || provider == "deveco") &&
		(task.SeeyonWorkflow != nil || ctx.SystemInstructions != "" || ctx.AgentInstructions != "" ||
			ctx.WorkspaceContext != "" || ctx.ProjectDescription != "" || len(promptcontext.Overflow(fields)) > 0) {
		return fmt.Errorf("%s custom profiles pass the task prompt in process arguments and cannot deliver task guidance, private context files or frozen workflow snapshots; use the built-in local runtime or a stream-based profile", provider)
	}
	dir, refs, err := promptcontext.Offload(tempDir, fields)
	if err != nil {
		return err
	}
	task.contextDir = dir
	var guidance []string
	for _, field := range fields {
		ref, stored := refs[field.Name]
		if !stored {
			continue
		}
		switch field.Name {
		case "reply-targets.md":
			task.replyTargetsFile = ref
			continue
		case "comments.json":
			task.foldedCommentsFile = ref
			continue
		case "trigger.json":
			task.triggerPayloadFile = ref + "; inspect the fields needed for this run."
			continue
		case "trigger-comment.md":
			if task.TriggerAuthorType == "member" && issueMemberSkillTurn(*task) {
				task.offloadedTriggerSkills = activeSlashSkillMatches(field.Text)
			}
			task.TriggerCommentContent = "Read the full request from " + ref + "."
			continue
		case "agent-instructions.md":
			ctx.AgentInstructions = "Apply all instructions in " + ref + " before acting."
		case "workspace.md":
			ctx.WorkspaceContext = "Apply all workspace guidance in " + ref + " before acting."
		case "project.md":
			ctx.ProjectDescription = "Read project context from " + ref + "."
		default:
			continue
		}
		// A changed file of the same length otherwise has the same pointer in
		// the stable brief. Give each revision an identity in the turn itself.
		sum := sha256.Sum256([]byte(field.Text))
		guidance = append(guidance, fmt.Sprintf("%s@%x", field.Name, sum[:8]))
	}
	task.guidanceRevisions = strings.Join(guidance, ", ")
	return nil
}

func needsStreamedTaskContext(task *Task, provider string, custom bool) bool {
	if custom {
		switch provider {
		case "antigravity", "deveco", "openclaw":
			// These adapters pass the user prompt as a process argument.
			return false
		case "kimi", "traecli", "qwenpaw":
			// These families already receive the runtime brief via SystemPrompt.
			return false
		default:
			return true
		}
	}
	return provider == "opencode" && task.Agent != nil && agent.OpenCodeTargetsServer(task.Agent.CustomArgs)
}

func runtimeTurnPrompt(task Task, provider string, endpoints map[string]string, native bool, opts []PromptOption) string {
	prompt, _, _ := runtimeTurnWithSkills(task, provider, endpoints, native, opts, nil, "")
	return prompt
}

func runtimeTurnWithSkills(task Task, provider string, endpoints map[string]string, native bool, opts []PromptOption, directories map[string]string, supplement string) (string, *agent.SkillInvocation, []ContextReceiptSource) {
	var sources []ContextReceiptSource
	opts = append(opts[:len(opts):len(opts)], func(o *promptOpts) { o.turnSources = &sources })
	prefix := task.inPlaceBriefBlock()
	base, invocation := buildRuntimePrompt(task, provider, directories, opts...)
	body := task.streamedGuidance
	if task.turnContext != nil && task.turnContext.ResetRunContext {
		body += "\nThis turn supplies the full run context. Discard earlier run-scoped directory, initiator, app and workflow information missing from this turn, including prior workflow files. Keep the conversation and its task goals.\n"
	}
	if task.contextDir != "" {
		body += fmt.Sprintf("\nCurrent task context directory: %q\n", task.contextDir)
	}
	if task.guidanceRevisions != "" {
		body += "Current guidance revisions: " + task.guidanceRevisions + ". Read files you have not applied at these revisions before acting.\n"
	}
	apps := agentapps.TaskToolInstructions(endpoints, native)
	bindings, _ := json.Marshal(task.AgentAppBindings)
	suffix := body + task.turnContext.Block("application tools", apps, string(bindings)) + appWarningsPrompt(task) + supplement
	prompt := prefix + base + suffix
	if invocation != nil {
		// Native skill providers rebuild from these fields and ignore the fallback string.
		invocation.Prompt = prefix + invocation.Prompt + suffix
		invocation.PlatformPrompt = prefix + invocation.PlatformPrompt + suffix
		prompt = invocation.FallbackPrompt()
	}
	if task.turnContext != nil {
		rest := len(prompt)
		for _, size := range task.turnContext.Bytes {
			rest -= size
		}
		task.turnContext.Bytes["task and trigger"] = rest
	}
	return prompt, invocation, sources
}

func sessionContextScope(task Task) promptcontext.Scope {
	return promptcontext.Scope{Workspace: task.WorkspaceID, Agent: task.AgentID, Runtime: task.RuntimeID, Issue: task.IssueID, Chat: task.ChatSessionID, Session: task.PriorSessionID}
}

func coldRuntimePrompt(task Task, provider string, endpoints map[string]string, native bool, opts []PromptOption) string {
	task.PriorSessionID = ""
	task.turnContext = nil
	return runtimeTurnPrompt(task, provider, endpoints, native, opts)
}
