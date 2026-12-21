package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/agentapps"
	"github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
	"github.com/multica-ai/multica/server/internal/seeyon/promptcontext"
	"github.com/multica-ai/multica/server/internal/seeyon/workflowcontext"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestPromptAndBriefBudget(t *testing.T) {
	chat := Task{ChatSessionID: "chat", ChatMessage: "Explain the change", ChatChannelType: "slack", InitiatorName: "Alice"}
	issue := Task{IssueID: "issue", InitiatorName: "Alice"}
	comment := issue
	comment.TriggerCommentID = "comment"
	comment.TriggerCommentContent = "Check the acceptance criteria."
	comment.IssueStateDeltaKnown = true
	comment.NewCommentsDeltaKnown = true
	wf := issue
	wf.Agent = &AgentData{Name: "Coordinator"}
	wf.SeeyonWorkflow = &workflowcontext.Payload{WorkflowID: "workflow", Role: "coordinator", Managed: true, Revision: 3, Summary: "Two independent nodes are ready for review.", PlanMarkdown: "Plan", StateJSON: "{}", DiscussionJSON: "[]"}
	attachSeeyonWorkflowSkill(&wf)
	prepareSeeyonWorkflowContext(&execenv.Environment{WorkDir: t.TempDir(), RootDir: t.TempDir()}, &wf, nil)
	for _, tc := range []struct {
		name          string
		task          Task
		warm          bool
		brief, prompt int
	}{
		{"cold chat", chat, false, 3100, 2900}, {"warm chat", chat, true, 3100, 220},
		{"cold issue", issue, false, 15300, 1900}, {"warm comment", comment, true, 15000, 1480},
		{"workflow coordinator", wf, false, 15500, 2450},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := tc.task
			var ledger promptcontext.Ledger
			key := sessionContextScope(task)
			task.turnContext = ledger.Begin(key, false)
			opts := []PromptOption{WithSharedLocalDirectory()}
			render := func() string {
				return runtimeTurnPrompt(task, "codex", map[string]string{"figma": "opaque"}, true, opts)
			}
			prompt := render()
			if tc.warm {
				ledger.Finish(key, "native-session", true, task.turnContext)
				task.PriorSessionID = "native-session"
				task.turnContext = ledger.Begin(sessionContextScope(task), true)
				prompt = render()
				if strings.Contains(prompt, "Connected Agent applications") || strings.Contains(prompt, "Shared working directory") {
					t.Fatal("unchanged context repeated")
				}
				full := coldRuntimePrompt(task, "codex", map[string]string{"figma": "opaque"}, true, opts)
				if !strings.Contains(full, "Connected Agent applications") || !strings.Contains(full, "Shared working directory") {
					t.Fatal("cold fallback lost context")
				}
			}
			ctx := execenv.TaskContextForEnv{IssueID: task.IssueID, ChatSessionID: task.ChatSessionID, AgentName: "Reviewer", ChatChannelType: task.ChatChannelType, IsSquadLeader: task.IsLeaderTask, PriorSessionResumed: tc.warm, SeeyonManagedRole: task.managedWorkflowRole(), AgentQuestionsEnabled: true, ParkedStatusKeys: &[]string{"backlog"}}
			if task.Agent != nil {
				ctx.AgentSkills = convertSkillsForEnv(task.Agent.Skills)
			}
			brief, err := execenv.InjectRuntimeConfig(t.TempDir(), "codex", ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("brief=%d prompt=%d bytes", len(brief), len(prompt))
			if len(brief) > tc.brief || len(prompt) > tc.prompt {
				t.Errorf("context exceeds budget %d/%d", tc.brief, tc.prompt)
			}
		})
	}
}

func TestTaskContextOverflowRoundTrip(t *testing.T) {
	temp := t.TempDir()
	large := strings.Repeat("一", 4096)
	payload := json.RawMessage(`{"input":"` + strings.Repeat("x", 250<<10) + `"}`)
	task := Task{AutopilotRunID: "run", AutopilotTriggerPayload: payload, TriggerCommentContent: large, CoalescedComments: []CoalescedCommentData{{ID: "folded", ThreadID: "other", Content: large}}}
	ctx := execenv.TaskContextForEnv{ProjectDescription: large, WorkspaceContext: large, AgentInstructions: large}
	if err := budgetTaskContext(temp, &task, &ctx, "codex", false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"trigger.json": string(payload), "trigger-comment.md": large, "project.md": large, "workspace.md": large, "agent-instructions.md": large} {
		data, err := os.ReadFile(filepath.Join(task.contextDir, name))
		if err != nil || string(data) != want {
			t.Fatalf("incomplete %s: %v", name, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(task.contextDir, "comments.json"))
	if err != nil {
		t.Fatal(err)
	}
	var comments []CoalescedCommentData
	if json.Unmarshal(data, &comments) != nil || len(comments) != 1 || comments[0] != task.CoalescedComments[0] {
		t.Fatal("incomplete coalesced comments")
	}
	p := runtimeTurnPrompt(task, "codex", nil, false, nil)
	if len(p) > 2200 || !strings.Contains(p, "trigger.json") || !strings.Contains(p, task.contextDir) {
		t.Errorf("unexpected autopilot prompt size %d", len(p))
	}
	task.IssueID = "issue"
	task.TriggerCommentID = "trigger"
	p = runtimeTurnPrompt(task, "claude", nil, false, nil)
	for _, want := range []string{"comments.json", "trigger-comment.md", "--parent folded", "--parent trigger"} {
		if !strings.Contains(p, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(p, large) {
		t.Fatal("comment still inlined")
	}
}

func TestApplicationRouterPreservesFigmaBundle(t *testing.T) {
	b := agentapps.ResourceBundle{Registry: catalog.DefaultRegistry()}
	skills, err := b.Load(t.Context(), "figma")
	if err != nil {
		t.Fatal(err)
	}
	task := Task{Agent: &AgentData{}, AgentAppBindings: []protocol.AgentAppTaskBinding{{PluginID: "figma"}}}
	for _, s := range skills {
		part := SkillData{Name: s.Name, Description: s.Description, Content: s.Content, Source: "agentapp/figma"}
		for _, f := range s.Files {
			part.Files = append(part.Files, SkillFileData{Path: f.Path, Content: f.Content})
		}
		task.Agent.Skills = append(task.Agent.Skills, part)
	}
	routed := routeApplicationSkills(task)
	if len(routed) != 1 || len(skills) <= 3 {
		t.Fatalf("discovery entries %d -> %d", len(skills), len(routed))
	}
	paths := map[string]bool{}
	for _, f := range routed[0].Files {
		if paths[f.Path] || filepath.Base(f.Path) == "SKILL.md" {
			t.Fatal(f.Path)
		}
		paths[f.Path] = true
	}
	for _, s := range skills {
		prefix := "references/" + s.Name + "/"
		if !paths[prefix+"guide.md"] || !strings.Contains(routed[0].Content, prefix+"guide.md") {
			t.Fatal(s.Name)
		}
		for _, f := range s.Files {
			if !paths[prefix+f.Path] {
				t.Fatal(f.Path)
			}
		}
	}
	t.Logf("%d skills -> 1 discovery entry, %d supporting files", len(skills), len(paths))
}

func TestRunTaskReadsPrivateOverflowAndResumesWithDelta(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	d, _, closeServer := newLeaderReuseTestDaemon(t)
	defer closeServer()
	capture := t.TempDir()
	const fake = `#!/bin/sh
IFS= read -r line
printf '%s' "$line" > "$CAPTURE/$MULTICA_TASK_ID.prompt"
cat "$TMPDIR/context/trigger-comment.md" > "$CAPTURE/$MULTICA_TASK_ID.body" || exit 1
printf '%s' "$TMPDIR" > "$CAPTURE/$MULTICA_TASK_ID.dir"
printf '%s\n' '{"type":"system","session_id":"session-leader-reuse"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"session-leader-reuse","result":"done"}'
`
	writeTestExecutable(t, d.cfg.Agents["claude"].Path, []byte(fake))
	var prior TaskResult
	for _, id := range []string{"task-first", "task-next"} {
		task := leaderReuseTestTask(id)
		task.Agent.CustomEnv = map[string]string{"CAPTURE": capture}
		task.TriggerCommentID = "comment"
		task.TriggerCommentContent = strings.Repeat("字", 4500)
		task.InitiatorName = "Ledger Initiator"
		task.InitiatorEmail = "sender@example.test"
		task.PriorSessionID = prior.SessionID
		task.PriorWorkDir = prior.WorkDir
		result, err := d.runTask(t.Context(), task, "claude", 0, d.logger)
		if err != nil || result.Status != "completed" {
			t.Fatalf("run: %s %v", result.Status, err)
		}
		read := func(suffix string) string {
			raw, err := os.ReadFile(filepath.Join(capture, id+suffix))
			if err != nil {
				t.Fatal(err)
			}
			return string(raw)
		}
		if read(".body") != task.TriggerCommentContent {
			t.Fatal("fake CLI did not receive complete request")
		}
		prompt := read(".prompt")
		if !strings.Contains(prompt, "trigger-comment.md") || strings.Contains(prompt, task.TriggerCommentContent) || strings.Contains(prompt, "Ledger Initiator") != (prior.SessionID == "") {
			t.Fatalf("wrong prompt on %s: %s", id, prompt)
		}
		if _, err := os.Stat(read(".dir")); !os.IsNotExist(err) {
			t.Fatalf("private temp retained: %v", err)
		}
		prior = result
	}
}

func TestCombinedInlineBudgetAndManyThreads(t *testing.T) {
	small := strings.Repeat("s", 7000)
	ctx := execenv.TaskContextForEnv{AgentInstructions: small, WorkspaceContext: small, ProjectDescription: small}
	task := Task{}
	if err := budgetTaskContext(t.TempDir(), &task, &ctx, "codex", false); err != nil {
		t.Fatal(err)
	}
	if ctx.AgentInstructions != small || ctx.WorkspaceContext != small || ctx.ProjectDescription == small {
		t.Fatal("aggregate budget ignored")
	}
	task = Task{IssueID: "issue", TriggerCommentID: "last", TriggerCommentContent: "new message"}
	for i := range 400 {
		task.CoalescedComments = append(task.CoalescedComments, CoalescedCommentData{ID: fmt.Sprintf("thread-%d", i), Content: "reply"})
	}
	if err := budgetTaskContext(t.TempDir(), &task, &execenv.TaskContextForEnv{}, "codex", false); err != nil {
		t.Fatal(err)
	}
	p := runtimeTurnPrompt(task, "codex", nil, false, nil)
	if len(p) > 4000 || !strings.Contains(p, "reply-targets.md") {
		t.Fatalf("reply routing overflow: %d", len(p))
	}
	data, err := os.ReadFile(filepath.Join(task.contextDir, "reply-targets.md"))
	if err != nil || !strings.Contains(string(data), "--parent last") || !strings.Contains(string(data), "--parent thread-399") {
		t.Fatal("missing reply targets")
	}
}

func TestRevisedOffloadedGuidanceIsDistinguishableOnResume(t *testing.T) {
	// A native session may have already consumed the previous workspace rules.
	// Equal lengths do not mean the current reviewer or delivery is unchanged.
	var ledger promptcontext.Ledger
	task := Task{ChatSessionID: "native-chat", ChatMessage: "Continue the review.", PriorSessionID: "session"}
	scope := sessionContextScope(task)
	warmTurn := func(owner string) string {
		dir := t.TempDir()
		ctx := execenv.TaskContextForEnv{WorkspaceContext: strings.Repeat("Stable work rules.\n", 500) + "Approved reviewer: " + owner}
		current := task
		if err := budgetTaskContext(dir, &current, &ctx, "codex", false); err != nil {
			t.Fatal(err)
		}
		current.turnContext = ledger.Begin(scope, true)
		prompt := runtimeTurnPrompt(current, "codex", nil, false, nil)
		ledger.Finish(scope, scope.Session, true, current.turnContext)
		return strings.ReplaceAll(prompt, fmt.Sprintf("%q", current.contextDir), "<task-directory>")
	}
	warmTurn("Amber")
	unchanged := warmTurn("Amber")
	changed := warmTurn("Brian")
	if changed == unchanged || !strings.Contains(changed, "workspace.md") {
		t.Fatalf("new same-size workspace guidance has no revision/read instruction in the warm prompt: %q", changed)
	}
}

func TestClaimedSystemRoleStaysInlineWithOversizedNotes(t *testing.T) {
	const system = "Product role: route implementation through an assigned Issue; preview permission changes."
	notes := strings.Repeat("Check the ledger before dispatch.\n", 500)
	task := Task{ChatSessionID: "chat"}
	ctx := execenv.TaskContextForEnv{AgentName: "Renamed", ChatSessionID: "chat", SystemInstructions: system, AgentInstructions: notes}
	if err := budgetTaskContext(t.TempDir(), &task, &ctx, "codex", false); err != nil {
		t.Fatal(err)
	}
	brief, err := execenv.InjectRuntimeConfig(t.TempDir(), "claude", ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(brief, system) != 1 || strings.Contains(brief, notes) || !strings.Contains(brief, "agent-instructions.md") {
		t.Fatal("lost the inline role or the pointer to team notes")
	}
	data, err := os.ReadFile(filepath.Join(task.contextDir, "agent-instructions.md"))
	if err != nil || string(data) != notes {
		t.Fatalf("lost workspace instructions: %v", err)
	}
}

func TestCoordinatorChatRoutesWorkOutOfSharedCheckout(t *testing.T) {
	task := Task{ChatSessionID: "chat", Agent: &AgentData{Name: "Chief", ChatWorkViaIssue: true}}
	var ledger promptcontext.Ledger
	key := sessionContextScope(task)
	for i := 0; i < 2; i++ {
		task.turnContext = ledger.Begin(key, i != 0)
		got := BuildPrompt(task, "codex", WithSharedLocalDirectory())
		if strings.Contains(got, "reasonable for a small change") || !strings.Contains(got, "hand the full request to the assigned Issue") || !strings.Contains(got, "workflow create --help") {
			t.Fatalf("conflicting routing on turn %d", i+1)
		}
		if strings.Count(got, "quick-actions") != 1 || !strings.Contains(got, "including discussion") || !strings.Contains(got, "这次要直接安排任务，还是做成以后能复用的模板？") {
			t.Fatalf("turn %d did not connect the purpose question to the decision format", i+1)
		}
		ledger.Finish(key, "session", true, task.turnContext)
		key.Session = "session"
		task.PriorSessionID = "session"
	}
	channel := task
	channel.ChatChannelType = "slack"
	if strings.Contains(BuildPrompt(channel, "codex"), "quick-actions") {
		t.Fatal("external channel received a decision card instruction")
	}
	task.Agent = &AgentData{Name: "Mika"}
	task.turnContext = nil
	got := BuildPrompt(task, "codex", WithSharedLocalDirectory())
	if !strings.Contains(got, "reasonable for a small change") || strings.Contains(got, "hand the full request to the assigned Issue") {
		t.Fatal("ordinary agent's route changed based on its display name")
	}
	task.ChatSessionID = ""
	task.IssueID = "issue"
	task.Agent.ChatWorkViaIssue = true
	if strings.Contains(BuildPrompt(task, "codex"), "Handle requested platform configuration here") {
		t.Fatal("Mika issue run redirected into another issue")
	}
}

func TestCustomClaudeProfileReceivesOverflowOnInputStream(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stream-only profile fixture")
	}
	d, _, closeServer := newLeaderReuseTestDaemon(t)
	defer closeServer()
	binary := d.cfg.Agents["claude"].Path
	writeTestExecutable(t, binary, []byte(`#!/bin/sh
IFS= read -r request
printf '%s' "$request" > "$CAPTURE"
printf '%s\n' "$@" > "$CAPTURE.argv"
command_id=$(sed -n 's/.*"uuid":"\([[:xdigit:]-]*\)"}$/\1/p' "$CAPTURE")
printf '{"type":"command_lifecycle","command_uuid":"%s","state":"started"}\n' "$command_id"
printf '%s\n' '{"type":"system","session_id":"remote-session"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"remote-session","result":"done"}'
`))
	task := leaderReuseTestTask("remote-profile")
	d.runtimeIndex[task.RuntimeID] = Runtime{ID: task.RuntimeID, Provider: "claude", ProfileID: "remote"}
	d.recordProfileLaunch("remote", binary, "2.1.331", nil)
	capture := filepath.Join(t.TempDir(), "request")
	task.Agent.CustomEnv = map[string]string{"CAPTURE": capture}
	task.TriggerCommentID = "trigger"
	task.TriggerCommentContent = strings.Repeat("c", 256<<10)
	task.Agent.Instructions = strings.Repeat("a", 9<<10)
	task.WorkspaceContext = strings.Repeat("w", 9<<10)
	task.ProjectDescription = strings.Repeat("p", 9<<10)
	result, err := d.runTask(t.Context(), task, "claude", 0, d.logger)
	if err != nil || result.Status != "completed" {
		t.Fatalf("runTask: %s %v %s", result.Status, err, result.Comment)
	}
	prompt, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	argv, err := os.ReadFile(capture + ".argv")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{task.TriggerCommentContent, task.Agent.Instructions, task.WorkspaceContext, task.ProjectDescription} {
		if !strings.Contains(string(prompt), text) || strings.Contains(string(argv), text) {
			t.Fatalf("%d-byte field missing from stream or present in argv", len(text))
		}
	}
	if strings.Contains(string(prompt), "Current task context directory:") {
		t.Fatal("remote profile received a daemon-local context directory")
	}
}

func TestManagedMikaChatUsesAttachedWorkflowAcrossTurns(t *testing.T) {
	task := Task{ChatSessionID: "chat", Agent: &AgentData{ChatWorkViaIssue: true}, SeeyonWorkflow: &workflowcontext.Payload{WorkflowID: "flow", Role: "coordinator", Managed: true}}
	for _, session := range []string{"", "native-thread"} {
		task.PriorSessionID = session
		got := BuildPrompt(task, "claude", WithSharedLocalDirectory())
		for _, want := range []string{"existing workflow", "node and successor states", "plan-only request"} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q", want)
			}
		}
		if strings.Contains(got, "create and assign a todo Issue") {
			t.Fatal("managed coordinator directed to create a parallel issue")
		}
	}
}

func TestTaskOverflowDeliveryMatchesExecutionFilesystem(t *testing.T) {
	payload := json.RawMessage(`{"body":"` + strings.Repeat("x", 250<<10) + `"}`)
	policy := strings.Repeat("workspace rule\n", 900)
	for _, tc := range []struct {
		name, provider string
		custom         bool
		args           []string
		stream         bool
	}{
		{name: "local Claude", provider: "claude"},
		{name: "local Codex", provider: "codex"},
		{name: "local OpenCode", provider: "opencode", args: []string{"--standalone"}},
		{name: "Codex wrapper", provider: "codex", custom: true, stream: true},
		{name: "Hermes wrapper", provider: "hermes", custom: true, stream: true},
		{name: "Cursor wrapper", provider: "cursor", custom: true, stream: true},
		{name: "Pi wrapper", provider: "pi", custom: true, stream: true},
		{name: "OpenCode wrapper", provider: "opencode", custom: true, stream: true},
		{name: "OpenCode 1 attach", provider: "opencode", args: []string{"'--attach'", "http://different-host"}, stream: true},
		{name: "OpenCode 2 server", provider: "opencode", args: []string{"--server=http://127.0.0.1:4096"}, stream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := Task{AutopilotRunID: "run", AutopilotTriggerPayload: payload, Agent: &AgentData{CustomArgs: tc.args}}
			task.streamTaskContext = needsStreamedTaskContext(&task, tc.provider, tc.custom)
			ctx := execenv.TaskContextForEnv{WorkspaceContext: policy}
			if err := budgetTaskContext(t.TempDir(), &task, &ctx, tc.provider, tc.custom); err != nil {
				t.Fatal(err)
			}
			for _, prompt := range []string{runtimeTurnPrompt(task, tc.provider, nil, false, nil), coldRuntimePrompt(task, tc.provider, nil, false, nil)} {
				if strings.Contains(prompt, string(payload)) != tc.stream || strings.Contains(prompt, policy) != tc.stream {
					t.Fatal("wrong stream delivery for payload or workspace policy")
				}
			}
			if tc.stream {
				if task.contextDir != "" || !strings.Contains(ctx.WorkspaceContext, "current turn") {
					t.Fatal("streaming mode referenced a local file")
				}
			} else {
				for name, want := range map[string]string{"trigger.json": string(payload), "workspace.md": policy} {
					b, err := os.ReadFile(filepath.Join(task.contextDir, name))
					if err != nil || string(b) != want {
						t.Fatalf("bad local sidecar %s: %v", name, err)
					}
				}
			}
		})
	}
}

func TestNativeSkillTurnCarriesScopedContextAndDeliveredCorrectionsOnce(t *testing.T) {
	task := chatSkillTask("[/review](slash://skill/one) inspect this")
	task.SeeyonMemoryContext = "Unique required rule"
	task.SeeyonWorkflowContext = "Current workflow receipt"
	task.inPlaceRuntimeBrief = "Inline private brief"
	task.streamedGuidance = "Full streamed guidance"
	task.contextDir = t.TempDir()
	directories := map[string]string{"one": filepath.Join(t.TempDir(), "review")}
	prompt, invocation, sources := runtimeTurnWithSkills(task, "claude", nil, false, nil, directories, "Delivered correction")
	receipt := buildContextReceipt(contextReceiptInput{Prompt: prompt, TurnSources: sources, RuntimeBrief: task.inPlaceRuntimeBrief, BriefInPrompt: true})
	if len(sources) != 2 {
		t.Fatalf("expected only one memory and one workflow section, got %d", len(sources))
	}
	for kind, text := range map[string]string{ReceiptKindSeeyonMemory: task.SeeyonMemoryContext, ReceiptKindSeeyonWorkflow: task.SeeyonWorkflowContext, ReceiptKindRuntimeBrief: task.inPlaceRuntimeBrief} {
		src := receiptSource(t, receipt, kind, "")
		if src.Parent != ReceiptKindTaskPrompt || src.Delivery != ReceiptDeliveryEmbedded || src.Load != ReceiptLoadDelivered || src.Bytes != len(text) || src.SHA256 != receiptHash(text) {
			t.Errorf("invalid embedded source: %+v", src)
		}
	}
	wire, err := json.Marshal(receipt)
	if err != nil || strings.Contains(string(wire), task.SeeyonMemoryContext) || strings.Contains(string(wire), task.SeeyonWorkflowContext) || strings.Contains(string(wire), task.contextDir) {
		t.Fatal("receipt leaked private task context")
	}
	if invocation == nil || invocation.FallbackPrompt() != prompt {
		t.Fatal("skill dispatch and fallback disagree")
	}
	for _, text := range []string{prompt, invocation.Prompt, invocation.PlatformPrompt} {
		for _, want := range []string{task.SeeyonMemoryContext, task.SeeyonWorkflowContext, task.inPlaceRuntimeBrief, task.streamedGuidance, "Delivered correction", "Current task context directory"} {
			if strings.Count(text, want) != 1 {
				t.Errorf("expected one copy of %q in skill turn", want)
			}
		}
	}
	if !strings.Contains(invocation.UserMessage, "inspect this") || strings.Contains(invocation.PlatformPrompt, "inspect this") {
		t.Fatal("skill context repeated user instructions")
	}
}

func TestExplicitSkillsRespectCommentOverflow(t *testing.T) {
	task := chatSkillTask("")
	task.ChatSessionID = ""
	task.IssueID, task.TriggerCommentID, task.TriggerAuthorType = "issue", "last", "member"
	huge := strings.Repeat("detail", 2048)
	task.TriggerCommentContent = huge + " [/review](slash://skill/one)"
	task.CoalescedComments = []CoalescedCommentData{{ID: "first", AuthorType: "member", Content: huge + " [/check](slash://skill/two)"}}
	if err := budgetTaskContext(t.TempDir(), &task, &execenv.TaskContextForEnv{}, "claude", false); err != nil {
		t.Fatal(err)
	}
	prompt, invocation, _ := runtimeTurnWithSkills(task, "claude", nil, false, nil, map[string]string{"one": t.TempDir(), "two": t.TempDir()}, "")
	if invocation == nil || len(invocation.Skills) != 2 {
		t.Fatal("offloaded explicit selections were lost")
	}
	for _, text := range []string{prompt, invocation.PlatformPrompt, invocation.UserMessage} {
		if strings.Contains(text, huge) || !strings.Contains(text, "comments.json") || !strings.Contains(text, "trigger-comment.md") {
			t.Fatalf("unexpected overflow in %d-byte invocation", len(text))
		}
	}
}

func TestClaudeSkillSplitKeepsInlineAndOffloadedRequestsSeparate(t *testing.T) {
	const ask = "[/review](slash://skill/one)核对边界"
	long := strings.Repeat("detail", 2048) + " [/review](slash://skill/one)"
	for _, tc := range []struct{ name, trigger, earlier, file string }{
		{"earlier offloaded", ask, long, "comments.json"},
		{"trigger offloaded", long, ask, "trigger-comment.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := issueSkillTask(tc.trigger)
			task.CoalescedComments = []CoalescedCommentData{{ID: "early", ThreadID: "earlier", AuthorType: "member", Content: tc.earlier}}
			if err := budgetTaskContext(t.TempDir(), &task, &execenv.TaskContextForEnv{}, "claude", false); err != nil {
				t.Fatal(err)
			}
			fallback, inv := buildRuntimePrompt(task, "claude", issueSkillDirs(t))
			if inv == nil || strings.Contains(inv.UserMessage, "/review-code") || !strings.Contains(inv.PlatformPrompt, "--parent early") ||
				!strings.Contains(inv.PlatformPrompt, "[ask 1]") || !strings.Contains(inv.UserMessage, "[ask 1] 核对边界") {
				t.Fatal("expected one native selection and preserved reply routing")
			}
			for _, text := range []string{fallback, inv.PlatformPrompt + inv.UserMessage} {
				if strings.Count(text, "核对边界") != 1 || strings.Contains(text, "detail") || !strings.Contains(text, tc.file) {
					t.Errorf("incorrect delivery for %s: %s", tc.name, text)
				}
			}
		})
	}
}

func TestOffloadedCommentEditsWithdrawOldInstructionsOnResume(t *testing.T) {
	const edited = "2026-10-26T02:20:00Z"
	long := strings.Repeat("corrected text", 1024)
	for _, tc := range []struct{ name, trigger, folded string }{
		{"trigger only", edited, ""},
		{"folded only", "", edited},
		{"both", edited, edited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := Task{
				IssueID: "issue", PriorSessionID: "prior",
				TriggerCommentID: "trigger", TriggerCommentContent: long, TriggerCommentEditedAt: tc.trigger,
				CoalescedComments: []CoalescedCommentData{{ID: "earlier", Content: long, EditedAt: tc.folded, Revision: 2}},
			}
			if err := budgetTaskContext(t.TempDir(), &task, &execenv.TaskContextForEnv{}, "claude", false); err != nil {
				t.Fatal(err)
			}
			prompt := BuildPrompt(task, "claude")
			for _, want := range []string{"trigger-comment.md", "comments.json", "plans that depended on it, as withdrawn"} {
				if strings.Count(prompt, want) != 1 {
					t.Errorf("expected one %q in resumed prompt", want)
				}
			}
			if tc.folded != "" && !strings.Contains(prompt, "edited_at") {
				t.Error("no way to identify superseded comments in the file")
			}
			if strings.Contains(prompt, long) || strings.Contains(prompt, "The text quoted in this prompt") {
				t.Error("current text is on disk, not quoted in the prompt")
			}
			task.PriorSessionID = ""
			if strings.Contains(BuildPrompt(task, "claude"), "plans that depended on it, as withdrawn") {
				t.Error("cold turn has no previous wording to withdraw")
			}
		})
	}
}
