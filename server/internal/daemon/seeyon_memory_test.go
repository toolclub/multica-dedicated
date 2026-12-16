package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/seeyon/agentmemory"
)

func TestSeeyonMemoryAppearsOnEveryPromptSurface(t *testing.T) {
	b := agentmemory.Bundle{Format: agentmemory.Format, WorkspaceID: uuid.NewString(), AgentID: uuid.NewString(), TaskID: uuid.NewString(), CapturedAt: time.Now().UTC().Format(time.RFC3339Nano), Entries: []agentmemory.Entry{{ID: uuid.NewString(), Kind: "rule", Title: "Verification", Content: "Memory regression marker.", LoadMode: "always", Scope: "agent", Selected: true}}}
	b.Entries[0].Checksum = agentmemory.Digest(b.Entries[0].Content)
	b.Seal()
	task := Task{ID: b.TaskID, AgentID: b.AgentID, WorkspaceID: b.WorkspaceID, Agent: &AgentData{Name: "Fixture"}, SeeyonMemory: &b}
	if err := prepareSeeyonMemory(context.Background(), &task, &execenv.Environment{WorkDir: t.TempDir()}, "daemon", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(task.SeeyonMemoryRelease)
	for _, surface := range []string{"issue", "chat", "comment", "autopilot"} {
		t.Run(surface, func(t *testing.T) {
			copy := task
			switch surface {
			case "chat":
				copy.ChatSessionID = uuid.NewString()
			case "comment":
				copy.TriggerCommentID = uuid.NewString()
			case "autopilot":
				copy.AutopilotRunID = uuid.NewString()
			}
			copy.PriorSessionID = "previous-session"
			prompt := BuildPrompt(copy, "pi")
			if strings.Count(prompt, "Memory regression marker.") != 1 {
				t.Fatal("memory not injected once into current turn")
			}
		})
	}
}

func TestSeeyonMemoryRejectsWrongBinding(t *testing.T) {
	b := agentmemory.Bundle{Format: agentmemory.Format, WorkspaceID: uuid.NewString(), AgentID: uuid.NewString(), TaskID: uuid.NewString(), Root: t.TempDir()}
	b.Seal()
	task := Task{ID: b.TaskID, AgentID: b.AgentID, WorkspaceID: b.WorkspaceID, SeeyonMemory: &b}
	if err := prepareSeeyonMemory(context.Background(), &task, &execenv.Environment{WorkDir: t.TempDir()}, "daemon", t.TempDir()); err == nil {
		t.Fatal("unbound root accepted")
	}
	if task.SeeyonMemoryContext != "" {
		t.Fatal("context exposed before materialization")
	}
}

func TestSeeyonMemoryBlockedWorkspaceUsesPrivateSnapshot(t *testing.T) {
	workspace, private := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, ".agents"), []byte("user-owned file"), 0600); err != nil {
		t.Fatal(err)
	}
	b := agentmemory.Bundle{Format: agentmemory.Format, WorkspaceID: uuid.NewString(), AgentID: uuid.NewString(), TaskID: uuid.NewString(), CapturedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	b.Seal()
	task := Task{ID: b.TaskID, AgentID: b.AgentID, WorkspaceID: b.WorkspaceID, SeeyonMemory: &b}
	if err := prepareSeeyonMemory(context.Background(), &task, &execenv.Environment{WorkDir: workspace, RootDir: private}, "daemon", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(task.SeeyonMemoryRelease)
	if task.SeeyonMemoryLocation != "execution" || !strings.HasPrefix(task.SeeyonMemoryIndexPath, private) || !strings.Contains(task.SeeyonMemoryContext, "private execution snapshot") {
		t.Fatal("missing safe fallback and disclosure")
	}
	data, err := os.ReadFile(filepath.Join(workspace, ".agents"))
	if err != nil || string(data) != "user-owned file" {
		t.Fatal("user path overwritten")
	}
}

func TestSeeyonMemoryAcknowledgesOnlyVerifiedSnapshotWithTaskIdentity(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer mat_memory_fixture" {
			t.Error("receipt must use task identity")
		}
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["checksum"] != "verified-digest" {
			t.Error("wrong digest receipt")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"delivered":true}`))
	}))
	defer srv.Close()
	d := &Daemon{client: NewClient(srv.URL)}
	task := Task{ID: uuid.NewString(), AuthToken: "mat_memory_fixture", SeeyonMemory: &agentmemory.Bundle{Checksum: "verified-digest"}}
	if err := d.acknowledgeSeeyonMemory(context.Background(), task); err == nil || calls != 0 {
		t.Fatal("unmaterialized snapshot acknowledged")
	}
	task.SeeyonMemoryContext = "verified instructions"
	if err := d.acknowledgeSeeyonMemory(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("missing receipt")
	}
	task.AuthToken = "member_credential"
	if err := d.acknowledgeSeeyonMemory(context.Background(), task); err == nil || calls != 1 {
		t.Fatal("runtime owner credential accepted")
	}
}

func TestSeeyonMemoryReceiptOutageDoesNotBlockExecution(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	d := &Daemon{client: NewClient(srv.URL)}
	task := Task{ID: uuid.NewString(), AuthToken: "mat_fixture", SeeyonMemory: &agentmemory.Bundle{Checksum: "digest"}, SeeyonMemoryContext: "verified"}
	before := time.Now()
	cancel := d.reportSeeyonMemory(context.Background(), task, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer cancel()
	if time.Since(before) > 100*time.Millisecond {
		t.Fatal("receipt blocks model launch")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background receipt did not start")
	}
	cancel()
}

func TestSeeyonMemoryReceiptRetriesTransientFailure(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write([]byte(`{"delivered":true}`))
	}))
	defer srv.Close()
	d := &Daemon{client: NewClient(srv.URL)}
	task := Task{ID: uuid.NewString(), AuthToken: "mat_fixture", SeeyonMemory: &agentmemory.Bundle{Checksum: "digest"}, SeeyonMemoryContext: "verified"}
	if err := d.acknowledgeSeeyonMemoryWithSchedule(context.Background(), task, []time.Duration{0, 0}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatal("transient receipt was not retried")
	}
}

func TestSeeyonMemoryResumedTurnAlwaysIncludesCurrentRequiredGuidance(t *testing.T) {
	task := Task{PriorSessionID: "compacted-native-session", SeeyonMemoryContext: "current required rule"}
	if got := seeyonMemoryTurnContext(task); got != task.SeeyonMemoryContext {
		t.Fatalf("resumed turn lost required guidance: %q", got)
	}
	task.SeeyonMemoryContext = "snapshot replaces previous rules; removed entries must not be used"
	if got := seeyonMemoryTurnContext(task); got != task.SeeyonMemoryContext {
		t.Fatal("removed guidance can survive native resume")
	}
}

func TestSeeyonMemoryTurnContextUsesResumedCompactDeltaAndFallsBackOnFreshRetry(t *testing.T) {
	ruleBody := strings.Repeat("Detailed mandatory rule text. ", 40)
	b := agentmemory.Bundle{
		Format:      agentmemory.Format,
		WorkspaceID: uuid.NewString(),
		AgentID:     uuid.NewString(),
		TaskID:      uuid.NewString(),
		CapturedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		Entries: []agentmemory.Entry{
			{ID: uuid.NewString(), Kind: "rule", Title: "Strict Rule", Content: ruleBody, Checksum: agentmemory.Digest(ruleBody), LoadMode: "always", Scope: "listing", Selected: true},
		},
	}
	b.Seal()
	prior := agentmemory.BuildPriorDelivery(b)
	task := Task{
		ID:                b.TaskID,
		AgentID:           b.AgentID,
		WorkspaceID:       b.WorkspaceID,
		Agent:             &AgentData{Name: "Fixture"},
		SeeyonMemory:      &b,
		SeeyonMemoryPrior: prior,
	}
	if err := prepareSeeyonMemory(context.Background(), &task, &execenv.Environment{WorkDir: t.TempDir()}, "daemon", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(task.SeeyonMemoryRelease)

	// Cold start: full instructions including rule body.
	cold := seeyonMemoryTurnContext(task)
	if !strings.Contains(cold, ruleBody) {
		t.Fatal("cold start missing full inline rule body")
	}

	// Warm resume with matching prior delivery: compact reminder without repeating rule body.
	resumed := task
	resumed.PriorSessionID = "native-session-1"
	compact := seeyonMemoryTurnContext(resumed)
	if strings.Contains(compact, ruleBody) {
		t.Fatalf("warm resume repeated unchanged rule body: %s", compact)
	}
	if !strings.Contains(compact, "unchanged from previous turn") || !strings.Contains(compact, task.SeeyonMemoryIndexPath) {
		t.Fatalf("warm resume missing checksum reminder/index path: %s", compact)
	}

	streamed := resumed
	streamed.streamTaskContext = true
	if got := seeyonMemoryTurnContext(streamed); strings.Count(got, ruleBody) != 1 {
		t.Error("remote wrapper cannot recover the required rule from a local file pointer")
	}

	// Fresh retry after dropped resume (PriorSessionID cleared or PriorSessionResumeUnavailable=true): full instructions.
	dropped := resumed
	dropped.PriorSessionResumeUnavailable = true
	if got := seeyonMemoryTurnContext(dropped); !strings.Contains(got, ruleBody) {
		t.Fatal("unavailable resume did not fall back to full memory instructions")
	}
	freshRetry := resumed
	freshRetry.PriorSessionID = ""
	if got := seeyonMemoryTurnContext(freshRetry); !strings.Contains(got, ruleBody) {
		t.Fatal("fresh retry without PriorSessionID did not emit full memory instructions")
	}

	// Internal backend fallback (e.g. Codex thread/resume -> thread/start):
	// cold fallback task renders full rules without duplicating continuity notice.
	fallbackPrompt := coldRuntimePrompt(resumed, "codex", nil, false, nil)
	if !strings.Contains(fallbackPrompt, ruleBody) {
		t.Fatal("cold fallback prompt missing full rule body")
	}
	if strings.Contains(fallbackPrompt, execenv.SessionContinuityNoticeIssue) || strings.Contains(fallbackPrompt, execenv.SessionContinuityNoticeChatTranscript) {
		t.Fatal("cold fallback prompt must not duplicate backend ResumeContinuityNotice")
	}
}

func TestSeeyonMemoryPrivateTaskFilesStayOutsideSharedWorkdir(t *testing.T) {
	workspace := t.TempDir()
	makeTask := func() Task {
		id := uuid.NewString()
		e := agentmemory.Entry{ID: uuid.NewString(), Kind: "rule", Title: "Procedure", Content: "Owner's procedure", LoadMode: "always", RequiredRead: true, Selected: true, Scope: "agent"}
		e.Checksum = agentmemory.Digest(e.Content)
		b := &agentmemory.Bundle{Format: agentmemory.Format, WorkspaceID: uuid.NewString(), AgentID: uuid.NewString(), TaskID: id, Entries: []agentmemory.Entry{e}, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano)}
		b.Seal()
		return Task{ID: id, AgentID: b.AgentID, WorkspaceID: b.WorkspaceID, SeeyonMemory: b}
	}
	task := makeTask()
	env := &execenv.Environment{WorkDir: workspace, RootDir: t.TempDir(), LocalDirectory: true}
	for range 2 {
		// A continued native session gets a new private directory and a valid
		// pointer for this turn even though the previous turn's path is gone.
		private := t.TempDir()
		if err := prepareSeeyonMemory(context.Background(), &task, env, "fixture-daemon", private); err != nil {
			t.Fatal(err)
		}
		if task.SeeyonMemoryLocation != "execution" || !strings.HasPrefix(task.SeeyonMemoryIndexPath, private+string(os.PathSeparator)) {
			t.Fatal("stored private documents outside task temp")
		}
		if _, err := os.Stat(task.SeeyonMemoryIndexPath); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(workspace, ".agents")); !os.IsNotExist(err) {
			t.Fatal("private materialization touched shared workspace")
		}
		if text := seeyonMemoryTurnContext(task); !strings.Contains(text, task.SeeyonMemoryIndexPath) {
			t.Fatal("current index absent from turn instructions")
		}
		task.SeeyonMemoryRelease()
		if err := os.RemoveAll(private); err != nil {
			t.Fatal(err)
		}
		task.PriorSessionID = "native"
		task.SeeyonMemoryPrior = agentmemory.BuildPriorDelivery(*task.SeeyonMemory)
	}
}
