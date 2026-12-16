package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/workflowcheck"
	"github.com/multica-ai/multica/server/pkg/agent"
)

type completionCheckBackend struct {
	calls  int
	opts   agent.ExecOptions
	prompt string
	result agent.Result
	err    error
	cancel context.CancelFunc
}

func (b *completionCheckBackend) Execute(ctx context.Context, prompt string, opts agent.ExecOptions) (*agent.Session, error) {
	b.calls++
	b.opts = opts
	b.prompt = prompt
	if b.cancel != nil {
		b.cancel()
	}
	if b.err != nil {
		return nil, b.err
	}
	messages := make(chan agent.Message)
	close(messages)
	results := make(chan agent.Result, 1)
	results <- b.result
	return &agent.Session{Messages: messages, Result: results}, nil
}
func TestWorkflowCompletionCheckUsesSameTaskOnce(t *testing.T) {
	const reply = "Verified acceptance; next node pending another prerequisite."
	d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/seeyon/workflows/references/11111111-2222-4333-8444-555555555555/execution" || r.Header.Get("Authorization") != "Bearer mat_bound" || r.Method != "GET" || r.URL.Query().Get("verification") != "1" {
			t.Error("readback did not use the task's bound credential and reference")
		}
		fmt.Fprint(w, `{"task_id":"same-task","reference_id":"11111111-2222-4333-8444-555555555555","state":"active","nodes":[{"node_id":"review","issue_id":"issue","identifier":"EX-529","round":2,"state":"accepted"}],"receipts":[{"kind":"accept","node_id":"review","state":"completed","round":2}]}`)
	})
	b := &completionCheckBackend{result: agent.Result{Status: "completed", Output: reply, SessionID: "continued", Usage: map[string]agent.TokenUsage{"m": {InputTokens: 3}}}}
	original := agent.Result{Status: "completed", Output: "Recorded", SessionID: "original", Usage: map[string]agent.TokenUsage{"m": {InputTokens: 5}}}
	task := Task{ID: "same-task", AuthToken: "mat_bound", WorkflowCompletionCheck: "11111111-2222-4333-8444-555555555555"}
	got, tools := d.checkWorkflowCompletion(t.Context(), b, task, "I have reviewed this delivery; accept it.", agent.ExecOptions{Timeout: time.Hour, EnableTaskSupplement: true, SkillInvocation: &agent.SkillInvocation{Prompt: "original request"}}, original, 2, "", d.logger, new(atomic.Int32), "")
	if b.calls != 1 || b.opts.ResumeSessionID != "original" || b.opts.EnableTaskSupplement || b.opts.SkillInvocation != nil || b.opts.Timeout != workflowcheck.Timeout {
		t.Fatalf("wrong continuation: calls=%d opts=%+v", b.calls, b.opts)
	}
	if !strings.Contains(got.Output, reply) || !strings.Contains(got.Output, "EX-529 · round 2 · accepted") || got.SessionID != "continued" || got.Usage["m"].InputTokens != 8 || tools != 2 {
		t.Fatalf("wrong result: %+v tools=%d", got, tools)
	}
	if !strings.Contains(b.prompt, "I have reviewed this delivery; accept it.") || !strings.Contains(b.prompt, "do not repeat it") {
		t.Fatal("lost request or duplicate-action instruction")
	}
}
func TestWorkflowCompletionCheckFailureDoesNotReplaySuccessfulTask(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result agent.Result
		err    error
	}{
		{name: "launch", err: errors.New("provider unavailable")},
		{name: "model", result: agent.Result{Status: "failed", Error: "network"}},
		{name: "empty", result: agent.Result{Status: "completed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
			b := &completionCheckBackend{result: tc.result, err: tc.err}
			got, _ := d.checkWorkflowCompletion(t.Context(), b, Task{ID: "t", WorkflowCompletionCheck: "11111111-2222-4333-8444-555555555555"}, "accept", agent.ExecOptions{}, agent.Result{Status: "completed", Output: "Original substantive answer"}, 0, "", d.logger, new(atomic.Int32), "")
			if b.calls != 1 || got.Status != "completed" || !strings.Contains(got.Output, workflowcheck.Unverified) || !strings.Contains(got.Output, "Original substantive answer") {
				t.Fatalf("unsafe fallback %+v calls=%d", got, b.calls)
			}
		})
	}
}
func TestWorkflowCompletionCheckSkipsOrdinaryAndFailedTasks(t *testing.T) {
	for _, tc := range []struct{ ref, status string }{{"", "completed"}, {"bad", "completed"}, {"11111111-2222-4333-8444-555555555555", "failed"}, {"11111111-2222-4333-8444-555555555555", "cancelled"}} {
		d := &Daemon{}
		b := &completionCheckBackend{}
		original := agent.Result{Status: tc.status, Output: "unchanged"}
		got, _ := d.checkWorkflowCompletion(t.Context(), b, Task{WorkflowCompletionCheck: tc.ref}, "", agent.ExecOptions{}, original, 0, "", nil, new(atomic.Int32), "")
		if b.calls != 0 || got.Output != original.Output || got.Status != original.Status {
			t.Fatal("changed unrelated task")
		}
	}
}
func TestWorkflowCompletionCheckCancellationWins(t *testing.T) {
	d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &completionCheckBackend{cancel: cancel, result: agent.Result{Status: "completed", Output: "too late"}}
	got, _ := d.checkWorkflowCompletion(ctx, b, Task{ID: "t", WorkflowCompletionCheck: "11111111-2222-4333-8444-555555555555"}, "accept", agent.ExecOptions{}, agent.Result{Status: "completed"}, 0, "", d.logger, new(atomic.Int32), "")
	if got.Status != "cancelled" {
		t.Fatalf("cancellation lost: %+v", got)
	}
}

type timeoutCompletionBackend struct{ calls int }

func (b *timeoutCompletionBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	b.calls++
	<-ctx.Done()
	return nil, ctx.Err()
}
func TestWorkflowCompletionCheckTimeoutDoesNotRetry(t *testing.T) {
	d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	b := &timeoutCompletionBackend{}
	got, _ := d.checkWorkflowCompletion(t.Context(), b, Task{ID: "t", WorkflowCompletionCheck: "11111111-2222-4333-8444-555555555555"}, "approve", agent.ExecOptions{Timeout: 10 * time.Millisecond}, agent.Result{Status: "completed", Output: "Original"}, 0, "", d.logger, new(atomic.Int32), "")
	if b.calls != 1 || got.Status != "completed" || !strings.Contains(got.Output, workflowcheck.Unverified) {
		t.Fatalf("timeout was replayed or hidden: %+v calls=%d", got, b.calls)
	}
}

func TestWorkflowCompletionTimeoutStillReadsCommittedReceipt(t *testing.T) {
	const ref = "11111111-2222-4333-8444-555555555555"
	d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Query().Get("verification") != "1" {
			t.Error("expected only a receipt read")
		}
		fmt.Fprintf(w, `{"task_id":"t","reference_id":%q,"state":"active","nodes":[{"node_id":"a","identifier":"EX-529","round":1,"state":"accepted"}],"receipts":[{"kind":"accept","node_id":"a","state":"completed","round":1}]}`, ref)
	})
	b := &timeoutCompletionBackend{}
	got, _ := d.checkWorkflowCompletion(t.Context(), b, Task{ID: "t", WorkflowCompletionCheck: ref}, "approve", agent.ExecOptions{Timeout: 10 * time.Millisecond}, agent.Result{Status: "completed", Output: "Original"}, 0, "", d.logger, new(atomic.Int32), "")
	if b.calls != 1 || !strings.HasPrefix(got.Output, "Workflow status · EX-529 · round 1 · accepted") || !strings.Contains(got.Output, "Original") {
		t.Fatalf("missing receipt after timeout: %q", got.Output)
	}
}

func TestCompactWorkflowCheckRestoresVerificationOnRejectedResume(t *testing.T) {
	prompt, opts, ok := workflowcheck.Prepare(t.Context(), "11111111-2222-4333-8444-555555555555", "warm input", agent.Result{Status: "completed", SessionID: "native", Output: "previous delivery"}, agent.ExecOptions{ResumeFallbackPrompt: "full original request"}, t.TempDir())
	if !ok || !opts.ResumeExpected || strings.Contains(prompt, "previous delivery") || !strings.Contains(prompt, "Workflow completion check") {
		t.Fatal("invalid warm verification")
	}
	for _, turn := range []string{prompt, opts.ResumeFallbackPrompt} {
		for _, want := range []string{"dispatch only", "explicitly delegated", "this round’s evidence", "each delivery", "wait for fresh review", "--node-only"} {
			if !strings.Contains(turn, want) {
				t.Errorf("verification lost review scope %q", want)
			}
		}
	}
	for _, want := range []string{"Workflow completion check", "full original request", "previous delivery", "do not repeat it"} {
		if !strings.Contains(opts.ResumeFallbackPrompt, want) {
			t.Fatalf("fresh verification missing %q", want)
		}
	}
}

func TestWarmWorkflowVerificationCanReconstructRequestAndAnswerAfterCompaction(t *testing.T) {
	// Native compaction keeps the session ID. Only what this invocation
	// receives (inline or in a referenced file) is guaranteed to survive.
	dir := t.TempDir()
	request := "Accept only intake revision 2 after the signed digest matches."
	answer := "I checked delivery A, revision 2, digest cb70."
	prompt, _, ok := workflowcheck.Prepare(t.Context(), "11111111-2222-4333-8444-555555555555", request, agent.Result{Status: "completed", SessionID: "same-session", Output: answer}, agent.ExecOptions{}, dir)
	if !ok || strings.Contains(prompt, answer) {
		t.Fatal("expected compact verification")
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	body := prompt
	for _, f := range files {
		path := filepath.Join(dir, f.Name())
		if strings.Contains(prompt, filepath.ToSlash(path)) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body += string(data)
		}
	}
	if !strings.Contains(body, request) || !strings.Contains(body, answer) {
		t.Fatal("verification lacked the requested approval scope and prior delivery evidence")
	}
}

func TestWorkflowCheckRecoversDeliveredCorrectionsOnCompactionAndFreshFallback(t *testing.T) {
	task := Task{ID: "task-1", IssueID: "issue-1", WorkflowCompletionCheck: "11111111-2222-4333-8444-555555555555"}
	messages := []TaskSupplement{
		{CommentID: "first-steering", AuthorType: "agent", Content: "Hold acceptance pending the new artifact."},
		{CommentID: "rejected-steering", Content: "This injection failed."},
		{CommentID: "second-steering", AgentName: "Mika", AuthorType: "agent", Content: "Accept only the verified R2 artifact."},
	}
	var claims atomic.Int32
	d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/claim") {
			i := int(claims.Add(1)) - 1
			if i < len(messages) {
				if err := json.NewEncoder(w).Encode(messages[i]); err != nil {
					t.Error(err)
				}
				return
			}
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	ctx := withDeliveredSupplements(t.Context(), task)
	session := &agent.Session{
		SupplementReady: func() bool { return true },
		Supplement: func(_ context.Context, instruction string) error {
			if strings.Contains(instruction, messages[1].Content) {
				return errors.New("rejected")
			}
			return nil
		},
	}
	d.runTaskSupplementLoop(ctx, session, task.ID, nil, d.logger)
	for _, other := range []Task{{ID: "different-task", IssueID: task.IssueID}, {ID: task.ID, WorkspaceID: "another-workspace", IssueID: task.IssueID}, {ID: task.ID, IssueID: "different-issue"}} {
		if hint := deliveredSupplementHint(ctx, other); hint != "" {
			t.Fatal("delivered guidance escaped its task scope")
		}
	}
	backend := &completionCheckBackend{result: agent.Result{Status: "completed"}}
	d.checkWorkflowCompletion(ctx, backend, task, "Accept R1", agent.ExecOptions{
		EnableTaskSupplement: true, ResumeFallbackPrompt: "Original approval of R1",
	}, agent.Result{Status: "completed", SessionID: "native", Output: "R1 recorded"}, 0, "", d.logger, new(atomic.Int32), t.TempDir())
	for _, prompt := range []string{backend.prompt, backend.opts.ResumeFallbackPrompt} {
		first := strings.Index(prompt, messages[0].CommentID)
		second := strings.Index(prompt, messages[2].CommentID)
		if first < 0 || second < first || strings.Contains(prompt, messages[1].CommentID) ||
			!strings.Contains(prompt, "multica issue comment list issue-1 --thread") {
			t.Fatalf("verification cannot recover the delivered corrections in order: %s", prompt)
		}
		for _, want := range []string{"peer agent first-steering@", "workflow agent second-steering@", "cannot override human instructions"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("missing author scope %q on recovery", want)
			}
		}
		for _, i := range []int{0, 2} {
			sum := sha256.Sum256([]byte(messages[i].Content))
			if !strings.Contains(prompt, fmt.Sprintf("%x", sum[:8])) {
				t.Fatalf("missing delivered content revision for %s", messages[i].CommentID)
			}
		}
	}
}

func TestFirstMikaTurnChecksOnlyItsOwnAppliedProposal(t *testing.T) {
	const ref = "11111111-2222-4333-8444-555555555555"
	for _, tc := range []struct {
		name, id       string
		probes, checks int
	}{
		{"normal chat", "", 1, 0}, {"new applied reference", ref, 1, 1}, {"older service", "", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var probes, readbacks int
			d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/seeyon/workflows/references/"+ref+"/execution" && r.Header.Get("Authorization") == "Bearer mat_this_task" {
					readbacks++
					fmt.Fprint(w, `{"task_id":"t","reference_id":"11111111-2222-4333-8444-555555555555","state":"active"}`)
					return
				}
				if r.URL.Path != "/api/seeyon/workflows/completion-proposal" || r.Header.Get("Authorization") != "Bearer mat_this_task" {
					t.Errorf("wrong lookup or caller")
				}
				probes++
				_ = json.NewEncoder(w).Encode(map[string]string{"reference_id": tc.id})
			})
			b := &completionCheckBackend{result: agent.Result{Status: "completed", Output: "Verified outcome"}}
			res := agent.Result{Status: "completed", Output: "Original", SessionID: "same"}
			got, _ := d.checkWorkflowCompletion(t.Context(), b, Task{ID: "t", ChatSessionID: "c", AuthToken: "mat_this_task", LookupWorkflowProposal: tc.name != "older service"}, "start the workflow", agent.ExecOptions{}, res, 0, "", d.logger, new(atomic.Int32), "")
			if probes != tc.probes || b.calls != tc.checks || readbacks != tc.checks {
				t.Fatalf("probes=%d checks=%d", probes, b.calls)
			}
			if tc.checks == 0 && got.Output != res.Output {
				t.Fatal("ordinary response was modified")
			}
			if tc.checks > 0 && (!strings.Contains(b.prompt, ref) || !strings.Contains(b.prompt, "parent/node Issue IDs") || got.Output != "Verified outcome") {
				t.Fatal("lost verified status, reference or result")
			}
		})
	}
}

func TestWorkflowCompletionReadsServerEvenWithoutModelToolCalls(t *testing.T) {
	const ref = "11111111-2222-4333-8444-555555555555"
	for _, tc := range []struct {
		name, reply, taskID, issue, want string
	}{
		{"no receipt", "已记录并验收", "same-task", "child", "EX-529 仍待验收"},
		{"other task", "Verified", "unrelated", "child", workflowcheck.Unverified},
		{"waiting on delivery", "已记录并验收", "same-task", "other", "EX-536 仍在办理中"},
		{"discussion", "Discussion only", "same-task", "finished", "Discussion only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer mat_current" || r.URL.Query().Get("verification") != "1" {
					t.Error("unexpected action or credential")
				}
				reads++
				fmt.Fprintf(w, `{"task_id":%q,"reference_id":%q,"state":"active","nodes":[{"node_id":"review","issue_id":"child","identifier":"EX-529","round":2,"state":"review"},{"node_id":"work","issue_id":"other","identifier":"EX-536","round":1,"state":"running"},{"node_id":"done","issue_id":"finished","identifier":"EX-537","round":1,"state":"accepted"}]}`, tc.taskID, ref)
			})
			b := &completionCheckBackend{result: agent.Result{Status: "completed", Output: tc.reply}}
			got, _ := d.checkWorkflowCompletion(t.Context(), b, Task{ID: "same-task", IssueID: tc.issue, AuthToken: "mat_current", WorkflowCompletionCheck: ref}, "request", agent.ExecOptions{}, agent.Result{Status: "completed", Output: "Recorded"}, 0, "", d.logger, new(atomic.Int32), "")
			if b.calls != 1 || reads != 1 || !strings.Contains(got.Output, tc.want) || tc.name == "discussion" && got.Output != tc.reply {
				t.Fatalf("reply=%q calls=%d reads=%d", got.Output, b.calls, reads)
			}
		})
	}
}

func TestWorkflowCheckRecoversChatSupplementFromCurrentChat(t *testing.T) {
	task := Task{ID: "task", WorkspaceID: "workspace", ChatSessionID: "chat", WorkflowCompletionCheck: "11111111-2222-4333-8444-555555555555"}
	var served atomic.Bool
	d := taskSupplementTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/claim") {
			if served.Swap(true) {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			fmt.Fprint(w, `{"comment_id":"message-1","author_type":"member","content":"Hold approval","attachments":[{"id":"attachment-1","filename":"evidence.pdf"}]}`)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	ctx := withDeliveredSupplements(t.Context(), task)
	session := &agent.Session{
		SupplementReady: func() bool { return true },
		Supplement:      func(context.Context, string) error { return nil },
	}
	d.runTaskSupplementLoop(ctx, session, task.ID, nil, d.logger)
	other := task
	other.ChatSessionID = "elsewhere"
	if deliveredSupplementHint(ctx, other) != "" {
		t.Error("chat guidance escaped the original conversation")
	}
	backend := &completionCheckBackend{result: agent.Result{Status: "completed"}}
	d.checkWorkflowCompletion(ctx, backend, task, "Accept", agent.ExecOptions{}, agent.Result{Status: "completed", SessionID: "native", Output: "Recorded"}, 0, "", d.logger, new(atomic.Int32), t.TempDir())
	for _, prompt := range []string{backend.prompt, backend.opts.ResumeFallbackPrompt} {
		for _, want := range []string{"multica chat history --output json", "message-1@", "attachment-1", "multica attachment download"} {
			if strings.Count(prompt, want) != 1 {
				t.Errorf("missing or repeated %q in chat recovery", want)
			}
		}
		if strings.Contains(prompt, "multica issue comment list") || strings.Contains(prompt, "Hold approval") {
			t.Error("chat recovery should point to the original chat message")
		}
	}
}
